package toolpins

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Every platform forge supports has an archive for each pinned tool, so a
// version bump without its sums fails here.
func TestPinsCoverEveryPlatform(t *testing.T) {
	t.Parallel()
	hexSum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, tool := range All() {
		for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}} {
			if s, ok := tool.SHA256(p[0], p[1]); !ok || !hexSum.MatchString(s) {
				t.Errorf("%s %s has no sha256 for %s/%s", tool.Name, tool.Version, p[0], p[1])
			}
		}
		if !sort.SliceIsSorted(tool.Archives, func(i, j int) bool {
			a, b := tool.Archives[i], tool.Archives[j]
			return a.GOOS < b.GOOS || (a.GOOS == b.GOOS && a.GOARCH < b.GOARCH)
		}) {
			t.Errorf("%s: archives are not sorted by GOOS, GOARCH", tool.Name)
		}
		seen := map[string]string{}
		for _, a := range tool.Archives {
			if !hexSum.MatchString(a.SHA256) {
				t.Errorf("%s: %s sha256 %q is not lower-case hex", tool.Name, a.Name, a.SHA256)
			}
			// Upstream publishes no executable sums, so these are held to
			// their shape only; internal/toolfetch's installer and its
			// opt-in live test hold them to the archives' contents.
			if !hexSum.MatchString(a.BinarySHA256) {
				t.Errorf("%s: %s binary_sha256 %q is not lower-case hex", tool.Name, a.Name, a.BinarySHA256)
			}
			// A bare executable's two sums are one; an archive's never are.
			if (a.Format == FormatBinary) != (a.BinarySHA256 == a.SHA256) {
				t.Errorf("%s: %s (%s) binary_sha256 %s vs sha256 %s: an archive's executable sum is not its own, a bare executable's is", tool.Name, a.Name, a.Format, a.BinarySHA256, a.SHA256)
			}
			if other, dup := seen[a.BinarySHA256]; dup {
				t.Errorf("%s: %s and %s share a binary_sha256; each platform's executable differs", tool.Name, a.Name, other)
			}
			seen[a.BinarySHA256] = a.Name
		}
	}
}

// Every pinned sum is the release's own: each archive's name and sha256 is a
// line of the release's checksums file (testdata, copied verbatim from the
// release, and named as the release names it: <repo>_<version>_checksums.txt),
// and every archive in that file is pinned. A bump copies the new checksums
// file in beside the new version.
func TestPinsMatchTheUpstreamChecksumsFiles(t *testing.T) {
	t.Parallel()
	for _, tool := range All() {
		file := filepath.Join("testdata", path.Base(tool.Repo)+"_"+strings.TrimPrefix(tool.Version, "v")+"_checksums.txt")
		upstream := readChecksums(t, file)
		pinned := map[string]string{}
		for _, a := range tool.Archives {
			pinned[a.Name] = a.SHA256
			if got, ok := upstream[a.Name]; !ok || got != a.SHA256 {
				t.Errorf("%s: %s pinned as %s, but %s says %q", tool.Name, a.Name, a.SHA256, file, got)
			}
		}
		// A bare-executable release's platform builds are
		// <name>-<goos>-<goarch>[.exe]; anything else it publishes (a
		// package, a variant build such as cosign's pivkey-pkcs11key) is
		// not one forge installs.
		bareExecutable := regexp.MustCompile(`^` + regexp.QuoteMeta(tool.Name) + `-(darwin|linux|windows)-[a-z0-9]+(\.exe)?$`)
		for name := range upstream {
			isArchive := strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".zip")
			if tool.ArchiveFormat == FormatBinary {
				isArchive = bareExecutable.MatchString(name)
			}
			if isArchive && pinned[name] == "" {
				t.Errorf("%s: %s publishes %s, which is not pinned", tool.Name, file, name)
			}
		}
	}
}

func readChecksums(t *testing.T, file string) map[string]string {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatalf("%v (a version bump must add the release's checksums file to testdata)", err)
	}
	defer func() { _ = f.Close() }()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if fields := strings.Fields(sc.Text()); len(fields) == 2 {
			out[fields[1]] = fields[0]
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAccessors(t *testing.T) {
	t.Parallel()
	g := Grype()
	if g.Name != "grype" || g.Version != GrypeVersion || g.Repo != "anchore/grype" || g.GoPackage != "github.com/anchore/grype/cmd/grype" {
		t.Errorf("Grype() = %+v", g)
	}
	if Syft().Version != SyftVersion {
		t.Errorf("Syft().Version = %s, want %s", Syft().Version, SyftVersion)
	}
	a, ok := g.Archive("linux", "amd64")
	want := Archive{GOOS: "linux", GOARCH: "amd64", Name: "grype_0.122.1_linux_amd64.tar.gz", Format: FormatTarGz,
		SHA256:       "f1ba7e2917ee1395618de20a98da0aa7c0fb1788927797651047c50502a37538",
		BinarySHA256: "322a7839c1c9f6c1b6ac0aa6b61a7d94139b7f24780b82a05b63caab56d4286b", Binary: "grype"}
	if !ok || a != want {
		t.Errorf("Archive(linux, amd64) = %+v, %v; want %+v", a, ok, want)
	}
	if bin, ok := g.BinarySHA256("linux", "amd64"); !ok || bin != want.BinarySHA256 {
		t.Errorf("BinarySHA256(linux, amd64) = %s, %v", bin, ok)
	}
	if a, _ := g.Archive("windows", "amd64"); a.Format != FormatZip || a.Binary != "grype.exe" || a.Name != "grype_0.122.1_windows_amd64.zip" {
		t.Errorf("windows archive = %+v", a)
	}
	if url, _ := g.ReleaseURL("linux", "amd64"); url != "https://github.com/anchore/grype/releases/download/v0.122.1/grype_0.122.1_linux_amd64.tar.gz" {
		t.Errorf("ReleaseURL = %s", url)
	}
	if url, _ := g.ReleaseURLFrom("https://mirror.example/gh/", "linux", "amd64"); url != "https://mirror.example/gh/anchore/grype/releases/download/v0.122.1/grype_0.122.1_linux_amd64.tar.gz" {
		t.Errorf("ReleaseURLFrom = %s", url)
	}
	for _, missing := range [][2]string{{"windows", "arm64"}, {"linux", "riscv64"}, {"plan9", "amd64"}} {
		if _, ok := g.SHA256(missing[0], missing[1]); ok {
			t.Errorf("grype pins %s/%s, which upstream does not publish", missing[0], missing[1])
		}
		if _, ok := g.BinarySHA256(missing[0], missing[1]); ok {
			t.Errorf("grype pins an executable for %s/%s, which upstream does not publish", missing[0], missing[1])
		}
		if _, ok := g.ReleaseURL(missing[0], missing[1]); ok {
			t.Errorf("ReleaseURL(%s/%s) reported a URL with no archive", missing[0], missing[1])
		}
	}
	if s, ok := Lookup("syft"); !ok || s.Name != "syft" {
		t.Errorf("Lookup(syft) = %+v, %v", s, ok)
	}
	if _, ok := Lookup("trivy"); ok {
		t.Error("Lookup found an unpinned tool")
	}
	var names []string
	for _, tool := range All() {
		names = append(names, tool.Name)
	}
	if strings.Join(names, ",") != "cosign,grype,kcl,syft" {
		t.Errorf("All() = %v, want cosign, grype, kcl, syft", names)
	}
}

// A consumer's edit to a returned Tool changes nothing anyone else sees.
func TestAccessorsReturnCopies(t *testing.T) {
	t.Parallel()
	g := Grype()
	g.Archives[0].SHA256 = "tampered"
	g.Version = "v0"
	if Grype().Archives[0].SHA256 == "tampered" || Grype().Version != GrypeVersion {
		t.Error("mutating a returned Tool changed the pins")
	}
}

// kcl's archives are named as kcl-lang/cli publishes them, not as goreleaser
// would, and every other tool's naming is unchanged by the pattern seam.
func TestKCLArchives(t *testing.T) {
	t.Parallel()
	k, ok := Lookup("kcl")
	if !ok || k.Version != KCLVersion || k.Repo != "kcl-lang/cli" || k.GoPackage != "" {
		t.Fatalf("Lookup(kcl) = %+v, %v", k, ok)
	}
	a, ok := k.Archive("linux", "amd64")
	want := Archive{GOOS: "linux", GOARCH: "amd64", Name: "kcl-v0.13.3-linux-amd64.tar.gz", Format: FormatTarGz,
		SHA256:       "37c8bf8e965f3f04f512a46fdb1ba471174d7d4592a831123115bcedb77d2633",
		BinarySHA256: "3b92dc24af189016ace046801f0558ec3dae7830f687c8eb2c87b06f19a80337", Binary: "kcl"}
	if !ok || a != want {
		t.Errorf("Archive(linux, amd64) = %+v, %v; want %+v", a, ok, want)
	}
	if a, _ := k.Archive("windows", "arm64"); a.Name != "kcl-v0.13.3-windows-arm64.zip" || a.Format != FormatZip || a.Binary != "kcl.exe" {
		t.Errorf("windows/arm64 archive = %+v", a)
	}
	if url, _ := k.ReleaseURL("darwin", "arm64"); url != "https://github.com/kcl-lang/cli/releases/download/v0.13.3/kcl-v0.13.3-darwin-arm64.tar.gz" {
		t.Errorf("ReleaseURL = %s", url)
	}
	// A platform kcl does not publish still has a name, in kcl's layout.
	if got := k.ArchiveName("linux", "riscv64"); got != "kcl-v0.13.3-linux-riscv64.tar.gz" {
		t.Errorf("ArchiveName(linux, riscv64) = %s", got)
	}
	if _, ok := k.SHA256("linux", "riscv64"); ok {
		t.Error("kcl pins linux/riscv64, which upstream does not publish")
	}
	if got := Syft().ArchiveName("linux", "riscv64"); got != "syft_1.57.2_linux_riscv64.tar.gz" {
		t.Errorf("Syft().ArchiveName = %s, want goreleaser's layout", got)
	}
}

// cosign publishes bare executables, not archives: each asset is named
// <name>-<goos>-<goarch>[.exe], is FormatBinary, and its executable sum is
// its own. Every other tool's naming and format is unchanged by the seam.
func TestCosignAssetsAreBareExecutables(t *testing.T) {
	t.Parallel()
	c, ok := Lookup("cosign")
	if !ok || c.Version != CosignVersion || c.Repo != "sigstore/cosign" || c.GoPackage != "github.com/sigstore/cosign/v2/cmd/cosign" || c.ArchiveFormat != FormatBinary {
		t.Fatalf("Lookup(cosign) = %+v, %v", c, ok)
	}
	a, ok := c.Archive("linux", "amd64")
	want := Archive{GOOS: "linux", GOARCH: "amd64", Name: "cosign-linux-amd64", Format: FormatBinary,
		SHA256:       "5fa3aa8eb78b8bdb29f129ee080a7581b411fa2240e270174f8b0ce18ef78905",
		BinarySHA256: "5fa3aa8eb78b8bdb29f129ee080a7581b411fa2240e270174f8b0ce18ef78905", Binary: "cosign"}
	if !ok || a != want {
		t.Errorf("Archive(linux, amd64) = %+v, %v; want %+v", a, ok, want)
	}
	if a, _ := c.Archive("windows", "amd64"); a.Name != "cosign-windows-amd64.exe" || a.Format != FormatBinary || a.Binary != "cosign.exe" {
		t.Errorf("windows/amd64 asset = %+v", a)
	}
	if url, _ := c.ReleaseURL("darwin", "arm64"); url != "https://github.com/sigstore/cosign/releases/download/v2.6.6/cosign-darwin-arm64" {
		t.Errorf("ReleaseURL = %s", url)
	}
	if _, ok := c.SHA256("windows", "arm64"); ok {
		t.Error("cosign pins windows/arm64, which upstream does not publish")
	}
	if got := c.ArchiveName("windows", "arm64"); got != "cosign-windows-arm64.exe" {
		t.Errorf("ArchiveName(windows, arm64) = %s", got)
	}
	if a, _ := Grype().Archive("windows", "amd64"); a.Format != FormatZip {
		t.Errorf("grype's windows archive format = %s, want %s", a.Format, FormatZip)
	}
}
