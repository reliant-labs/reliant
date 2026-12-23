package toolfetch

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/forge/pkg/toolpins"
)

// Every pinned archive has a compiled-in executable pin, and nothing else
// does: a release forge can install is one whose binary it can check
// without asking the cache.
func TestEveryArchivePinHasABinaryPin(t *testing.T) {
	t.Parallel()
	hexSum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, tool := range append(Tools(), Libraries()...) {
		if err := New().validate(tool); err != nil {
			t.Errorf("%s: %v", tool.Name, err)
		}
		if len(tool.BinaryChecksums) != len(tool.Checksums) {
			t.Errorf("%s: %d archive pins, %d executable pins", tool.Name, len(tool.Checksums), len(tool.BinaryChecksums))
		}
		seen := map[string]string{}
		for asset, bin := range tool.BinaryChecksums {
			if !hexSum.MatchString(bin) {
				t.Errorf("%s: executable pin for %s is %q", tool.Name, asset, bin)
			}
			// A bare executable (cosign) is its own archive; every
			// other release's executable differs from the archive.
			if (tool.AssetFormat == toolpins.FormatBinary) != (bin == tool.Checksums[asset]) {
				t.Errorf("%s: executable pin for %s is %s and the archive's is %s: they must be one for a bare executable and differ for an archive", tool.Name, asset, bin, tool.Checksums[asset])
			}
			if other, dup := seen[bin]; dup {
				t.Errorf("%s: %s and %s share an executable pin; each platform's binary differs", tool.Name, asset, other)
			}
			seen[bin] = asset
		}
	}
	missing := Syft
	missing.BinaryChecksums = map[string]string{}
	if err := New().validate(missing); err == nil || !strings.Contains(err.Error(), "executable checksum") {
		t.Errorf("a release with no executable pin validated: %v", err)
	}
}

// An archive that matches its pin but holds an executable that does not
// match ITS pin installs nothing: the two pins disagree, and forge trusts
// neither alone.
func TestInstallRefusesAnExecutableThatMissesItsPin(t *testing.T) {
	t.Parallel()
	archive := tarGz(t, "faketool", fakeBinary)
	tool := fakeTool(archive, nil)
	tool.BinaryChecksums[tool.Asset("linux", "amd64")] = sum([]byte("some other build"))
	rel := newRelease(t)
	rel.serve(tool, "linux", "amd64", archive)
	f := rel.fetcher(t, "linux")
	_, err := f.Ensure(context.Background(), tool)
	if !errors.Is(err, ErrChecksum) || !strings.Contains(err.Error(), "executable") {
		t.Fatalf("err = %v, want ErrChecksum for the executable", err)
	}
	if _, ok := f.Find(tool); ok {
		t.Error("an executable that missed its pin was installed")
	}
	assertNoStaging(t, f.CacheDir)
}

// TestPinnedBinaryChecksumsMatchTheirArchives re-derives every executable
// pin from the real release: download each pinned archive, verify it
// against its archive pin, and hash its executable. It needs the network
// and ~500 MB, so it runs only on request — after a version bump:
//
//	FORGE_TEST_TOOLFETCH_LIVE=1 go test -run TestPinnedBinaryChecksumsMatchTheirArchives ./internal/toolfetch/
func TestPinnedBinaryChecksumsMatchTheirArchives(t *testing.T) {
	testkit.Slow(t, "downloads every pinned syft, grype, kcl and cosign release asset")
	if os.Getenv("FORGE_TEST_TOOLFETCH_LIVE") != "1" {
		t.Skip("set FORGE_TEST_TOOLFETCH_LIVE=1 to download every pinned archive and re-derive the executable pins")
	}
	f := New()
	f.Client = http.DefaultClient
	for _, tool := range append(Tools(), Libraries()...) {
		for asset, want := range tool.Checksums {
			t.Run(asset, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, asset)
				url := f.BaseURL + "/" + tool.Repo + "/releases/download/" + tool.Version + "/" + asset
				got, err := f.download(context.Background(), url, path)
				if err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Fatalf("archive sha256 %s, pinned %s", got, want)
				}
				bin := tool.Binary(assetGOOS(t, tool, asset))
				out := filepath.Join(dir, "bin")
				if tool.AssetFormat == toolpins.FormatBinary {
					out = path
				} else if err := extractMember(path, asset, bin, out, 0o755); err != nil {
					t.Fatal(err)
				}
				if got, err := hashFile(out); err != nil || got != tool.BinaryChecksums[asset] {
					t.Errorf("executable sha256 %s (%v), pinned %s", got, err, tool.BinaryChecksums[asset])
				}
			})
		}
	}
}

// assetGOOS is the GOOS whose archive of tool is asset.
func assetGOOS(t *testing.T, tool Tool, asset string) string {
	t.Helper()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, goarch := range []string{"amd64", "arm", "arm64", "ppc64le", "riscv64", "s390x"} {
			if tool.Asset(goos, goarch) == asset {
				return goos
			}
		}
	}
	t.Fatalf("%s: no platform names the archive %s", tool.Name, asset)
	return ""
}

// libkcl's archives hold a shared library, not an executable named after
// the tool: Files names the member per GOOS, and it installs and verifies
// exactly as an executable does. A Files entry that would overwrite the
// entry's manifest is refused before anything is fetched.
func TestEnsureInstallsANamedLibrary(t *testing.T) {
	t.Parallel()
	const lib = "\x7fELF fake shared library"
	archive := tarGz(t, "./libkcl.so", lib)
	tool := Tool{Name: "libkcl", Version: "v1.2.3", Repo: "acme/kcl", AssetPattern: "kcl-lib-{version}-{goos}-{goarch}.{format}",
		Files:     map[string]string{"linux": "libkcl.so", "windows": "kcl.dll"},
		Checksums: map[string]string{}, BinaryChecksums: map[string]string{}}
	asset := tool.Asset("linux", "amd64")
	if asset != "kcl-lib-v1.2.3-linux-amd64.tar.gz" || tool.Binary("linux") != "libkcl.so" || tool.Binary("windows") != "kcl.dll" || tool.Binary("darwin") != "libkcl" {
		t.Fatalf("asset %s, files %s/%s/%s", asset, tool.Binary("linux"), tool.Binary("windows"), tool.Binary("darwin"))
	}
	tool.Checksums[asset] = sum(archive)
	tool.BinaryChecksums[asset] = sum([]byte(lib))
	rel := newRelease(t)
	rel.serve(tool, "linux", "amd64", archive)
	f := rel.fetcher(t, "linux")
	in, err := f.Ensure(context.Background(), tool)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(in.Path) != "libkcl.so" {
		t.Errorf("installed %s, want libkcl.so", in.Path)
	}
	if got, err := os.ReadFile(in.Path); err != nil || string(got) != lib {
		t.Errorf("library = %q, %v", got, err)
	}
	hits := rel.hits.Load()
	if again, ok := f.Find(tool); !ok || again.Path != in.Path || rel.hits.Load() != hits {
		t.Errorf("second lookup = %+v, %v (downloads %d -> %d), want a cache hit", again, ok, hits, rel.hits.Load())
	}

	bad := tool
	bad.Files = map[string]string{"linux": manifestName}
	if _, err := f.Ensure(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "unsafe file name") {
		t.Errorf("a file named like the manifest was accepted: %v", err)
	}
}

// The real libkcl pin resolves to kcl-lang/kcl's kcl-lib archives, for every
// platform kcl-lang.io/lib embeds a shared library for, at the KCL runtime
// release forge renders with (which the CLI, KCL.Version, may trail).
func TestLibKCLPinResolves(t *testing.T) {
	t.Parallel()
	if LibKCL.Version != templates.KCLRuntimeVersion || LibKCL.Repo != "kcl-lang/kcl" || LibKCL.GoPackage != "" {
		t.Fatalf("LibKCL = %+v", LibKCL)
	}
	files := map[string]string{"linux": "libkcl.so", "darwin": "libkcl.dylib", "windows": "kcl.dll"}
	for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		f := testFetcher(t.TempDir(), "https://github.com", p[0])
		f.GOARCH = p[1]
		if m := f.Method(LibKCL); m != MethodRelease {
			t.Errorf("%s/%s: Method = %s, want release", p[0], p[1], m)
		}
		ext := ".tar.gz"
		if p[0] == "windows" {
			ext = ".zip"
		}
		want := "https://github.com/kcl-lang/kcl/releases/download/" + LibKCL.Version + "/kcl-lib-" + LibKCL.Version + "-" + p[0] + "-" + p[1] + ext
		if got := f.URL(LibKCL); got != want {
			t.Errorf("%s/%s: URL = %s, want %s", p[0], p[1], got, want)
		}
		if got := LibKCL.Binary(p[0]); got != files[p[0]] {
			t.Errorf("%s: file %s, want %s", p[0], got, files[p[0]])
		}
	}
	for _, tool := range append(Tools(), FirstUseTools()...) {
		if tool.Name == LibKCL.Name {
			t.Errorf("libkcl is listed as a tool; it is a library (Libraries)")
		}
	}
}
