package libkcl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kcl-lang.io/lib/go/install"
	lib "kcl-lang.io/lib/go/lib"

	"github.com/reliant-labs/forge/internal/toolfetch"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The pins are the library the pinned kcl-lang.io/lib module embeds: a
// kcl-lang.io/lib bump that forgets toolfetch.LibKCL fails here, on every
// platform CI runs, with no network. This test binary is built without
// no_libembed, so lib.CliLib is this platform's embedded library.
func TestPinsAreTheModulesLibrary(t *testing.T) {
	t.Parallel()
	if toolfetch.LibKCL.Version != install.KCL_VERSION {
		t.Fatalf("toolfetch.LibKCL pins KCL %s, but kcl-lang.io/lib is %s: re-derive the pins (see toolfetch.LibKCL)",
			toolfetch.LibKCL.Version, install.KCL_VERSION)
	}
	if len(lib.CliLib) == 0 {
		t.Skip("built with no_libembed: no embedded library to compare the pin with")
	}
	asset := toolfetch.LibKCL.Asset(runtime.GOOS, runtime.GOARCH)
	want, ok := toolfetch.LibKCL.BinaryChecksums[asset]
	if !ok {
		t.Fatalf("kcl-lang.io/lib embeds a library for %s/%s, but toolfetch.LibKCL pins no %s", runtime.GOOS, runtime.GOARCH, asset)
	}
	if got := sum(lib.CliLib); got != want {
		t.Errorf("the embedded %s/%s library is %s; toolfetch.LibKCL pins %s", runtime.GOOS, runtime.GOARCH, got, want)
	}
}

// Every platform's pin, not only this host's: each pinned library equals the
// file the module vendors for that platform. It reads the module from the
// module cache through `go list`, which Go's test cache cannot see, so it is
// a slow test.
func TestEveryPinIsTheModulesLibrary(t *testing.T) {
	testkit.Slow(t, "runs go list to find kcl-lang.io/lib in the module cache")
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "kcl-lang.io/lib").Output()
	if err != nil {
		t.Fatalf("go list kcl-lang.io/lib: %v", err)
	}
	dir := strings.TrimSpace(string(out))
	for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		goos, goarch := p[0], p[1]
		asset := toolfetch.LibKCL.Asset(goos, goarch)
		want, ok := toolfetch.LibKCL.BinaryChecksums[asset]
		if !ok {
			t.Errorf("%s/%s: no pin for %s", goos, goarch, asset)
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "go", "lib", goos+"-"+goarch, toolfetch.LibKCL.Binary(goos)))
		if err != nil {
			t.Errorf("%s/%s: %v", goos, goarch, err)
			continue
		}
		if got := sum(data); got != want {
			t.Errorf("%s/%s: the module's library is %s; toolfetch.LibKCL pins %s", goos, goarch, got, want)
		}
	}
}

const fakeLib = "\x7fELF a fake libkcl"

// fakeProvider is a provider for linux/amd64 whose pin is fakeLib, with no
// environment, the native directory dir and a fetch that fails the test
// unless the case sets one.
func fakeProvider(t *testing.T, dir string) *provider {
	t.Helper()
	tool := toolfetch.Tool{Name: "libkcl", Version: "v9.9.9", Repo: "acme/kcl",
		AssetPattern: "kcl-lib-{version}-{goos}-{goarch}.{format}",
		Files:        map[string]string{"linux": "libkcl.so"},
		Checksums:    map[string]string{}, BinaryChecksums: map[string]string{}}
	asset := tool.Asset("linux", "amd64")
	tool.Checksums[asset] = sum([]byte("archive"))
	tool.BinaryChecksums[asset] = sum([]byte(fakeLib))
	return &provider{
		goos: "linux", goarch: "amd64", version: "v9.9.9", tool: tool,
		getenv:    func(string) string { return "" },
		nativeDir: func() (string, error) { return dir, nil },
		fetch: func(context.Context, toolfetch.Tool) (string, error) {
			t.Error("fetched, but the library was available without a download")
			return "", errors.New("no fetch")
		},
		url:    func(toolfetch.Tool) string { return "https://example.test/kcl-lib-v9.9.9-linux-amd64.tar.gz" },
		remove: os.Remove,
	}
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProvide(t *testing.T) {
	t.Parallel()

	t.Run("downloads into the tool cache when nothing else has it", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		fetched := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		calls := 0
		p.fetch = func(context.Context, toolfetch.Tool) (string, error) { calls++; return fetched, nil }
		data, src, err := p.provide(context.Background())
		if err != nil || src != SourceCache || string(data) != fakeLib || calls != 1 {
			t.Fatalf("provide = %q, %s, %v (fetches %d)", data, src, err, calls)
		}
	})

	t.Run("reuses the library the loader installed for this version", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
		writeFile(t, filepath.Join(dir, "libkcl.so"), fakeLib)
		data, src, err := fakeProvider(t, dir).provide(context.Background())
		if err != nil || src != SourceInstalled || string(data) != fakeLib {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}
	})

	t.Run("never trusts an installed library that misses the pin", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		version := writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
		writeFile(t, filepath.Join(dir, "libkcl.so"), "a corrupted library")
		p := fakeProvider(t, dir)
		fetched := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		p.fetch = func(context.Context, toolfetch.Tool) (string, error) { return fetched, nil }
		data, src, err := p.provide(context.Background())
		if err != nil || src != SourceCache || string(data) != fakeLib {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}
		// Left in place, the loader would load the corrupted file as this
		// version's; without it, the loader installs the verified bytes.
		if _, err := os.Stat(version); !os.IsNotExist(err) {
			t.Errorf("kcl.version still vouches for the corrupted library: %v", err)
		}
	})

	t.Run("FORGE_LIBKCL invalidates a poisoned current installation", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		version := writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
		writeFile(t, filepath.Join(dir, "libkcl.so"), "a corrupted library")
		good := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		p := fakeProvider(t, dir)
		p.getenv = func(string) string { return good }
		data, src, err := p.provide(context.Background())
		if err != nil || src != SourceEnv || string(data) != fakeLib {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}
		if _, err := os.Stat(version); !os.IsNotExist(err) {
			t.Errorf("kcl.version still vouches for the corrupted library: %v", err)
		}
	})

	for _, override := range []bool{false, true} {
		name := "download"
		if override {
			name = "override"
		}
		t.Run("failed invalidation blocks "+name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			version := writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
			writeFile(t, filepath.Join(dir, "libkcl.so"), "a corrupted library")
			p := fakeProvider(t, dir)
			if override {
				good := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
				p.getenv = func(string) string { return good }
			}
			// Inject a permission error rather than chmod: tests also run as root.
			p.remove = func(path string) error {
				if path != version {
					t.Errorf("removing %s, want %s", path, version)
				}
				return os.ErrPermission
			}
			data, src, err := p.provide(context.Background())
			if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), version) || data != nil || src != "" {
				t.Fatalf("provide = %q, %s, %v, want a failed invalidation with no loadable bytes", data, src, err)
			}
			if _, err := os.Stat(version); err != nil {
				t.Fatalf("failed invalidation unexpectedly removed the marker: %v", err)
			}
		})
	}

	t.Run("ignores another version's installed library", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		version := writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.8-linux-amd64")
		writeFile(t, filepath.Join(dir, "libkcl.so"), fakeLib)
		p := fakeProvider(t, dir)
		fetched := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		p.fetch = func(context.Context, toolfetch.Tool) (string, error) { return fetched, nil }
		if _, src, err := p.provide(context.Background()); err != nil || src != SourceCache {
			t.Fatalf("provide = %s, %v, want the tool cache", src, err)
		}
		if _, err := os.Stat(version); err != nil {
			t.Errorf("another version's kcl.version was touched: %v", err)
		}
	})

	t.Run("FORGE_LIBKCL wins and is verified", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
		writeFile(t, filepath.Join(dir, "libkcl.so"), fakeLib)
		good := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		p := fakeProvider(t, dir)
		p.getenv = func(k string) string {
			if k == EnvPath {
				return good
			}
			return ""
		}
		if data, src, err := p.provide(context.Background()); err != nil || src != SourceEnv || string(data) != fakeLib {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}

		bad := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), "another build")
		p.getenv = func(k string) string {
			if k == EnvPath {
				return bad
			}
			return ""
		}
		_, _, err := p.provide(context.Background())
		if !errors.Is(err, errMismatch) || !strings.Contains(err.Error(), EnvPath+"="+bad) || !strings.Contains(err.Error(), "https://example.test/") {
			t.Fatalf("err = %v, want a mismatch naming %s and where the right file is", err, EnvPath)
		}
	})

	t.Run("a failed download names every fix", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.fetch = func(context.Context, toolfetch.Tool) (string, error) {
			return "", errors.New("dial tcp: no route to host")
		}
		_, _, err := p.provide(context.Background())
		for _, want := range []string{"no route to host", "FORGE_TOOLS_MIRROR", "forge tools install libkcl", EnvPath, "https://example.test/"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to name %q", err, want)
			}
		}
	})

	t.Run("a platform with no pin says to build from source", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.goos = "plan9"
		if _, _, err := p.provide(context.Background()); err == nil || !strings.Contains(err.Error(), "go install github.com/reliant-labs/forge/cmd/forge") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a pin for another KCL version is refused", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.version = "v9.9.8"
		if _, _, err := p.provide(context.Background()); err == nil || !strings.Contains(err.Error(), "v9.9.8") {
			t.Fatalf("err = %v", err)
		}
	})
}

// A build that embeds the library uses it and never looks anywhere else.
func TestProvideEmbedded(t *testing.T) {
	if len(lib.CliLib) == 0 {
		t.Skip("built with no_libembed")
	}
	src, err := Provide(context.Background())
	if err != nil || src != SourceEmbedded {
		t.Fatalf("Provide = %s, %v, want the embedded copy", src, err)
	}
	Release()
	if len(lib.CliLib) == 0 {
		t.Fatal("Release dropped the embedded library")
	}
}
