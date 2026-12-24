package templates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scripts/forge.sh (project/forge.sh) runs the pinned forge from its signed
// release binary. These drive the real script with sh against a release and
// an npm registry laid out on disk (file:// URLs: curl reads them like
// https), so every branch — verify, refuse, fall back to a build, hand an
// unpublished pin to the forge on PATH — runs without a network.

// forgeShFixture is a project holding scripts/forge.sh, a release of a fake
// forge at version, and a registry whose npm package pins its checksum.
type forgeShFixture struct {
	t                     *testing.T
	project, cache, bin   string
	releases, registry    string
	version, asset, exe   string
	archive               []byte
	archiveSum, npmPinned string
}

func newForgeShFixture(t *testing.T, version string) *forgeShFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("scripts/forge.sh is a POSIX sh script; on Windows the Taskfile runs go run")
	}
	for _, tool := range []string{"sh", "curl", "tar", "gzip", "awk", "sed", "mktemp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	f := &forgeShFixture{t: t, project: t.TempDir(), cache: t.TempDir(), bin: t.TempDir(),
		releases: t.TempDir(), registry: t.TempDir(), version: version, exe: "forge",
		asset: "forge_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"}
	script, err := ProjectTemplates().Get("forge.sh")
	if err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.project, "scripts", "forge.sh"), script, 0o644)
	f.write(filepath.Join(f.project, "forge.yaml"), []byte("name: demo\nforge_version: "+version+" # the pin\n"), 0o644)
	// The fake forge says which build it is and exits with FAKE_EXIT.
	f.archive = tarGz(t, f.exe, []byte("#!/bin/sh\necho \"release forge $*\"\nexit \"${FAKE_EXIT:-0}\"\n"))
	sum := sha256.Sum256(f.archive)
	f.archiveSum = hex.EncodeToString(sum[:])
	f.npmPinned = f.archiveSum
	return f
}

func (f *forgeShFixture) write(path string, body []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, body, mode); err != nil {
		f.t.Fatal(err)
	}
}

// publish lays out the release (archive + checksums.txt) and, with npm, the
// npm package carrying the pinned checksums.
func (f *forgeShFixture) publish(npm bool) {
	f.t.Helper()
	dir := filepath.Join(f.releases, "download", f.version)
	f.write(filepath.Join(dir, f.asset), f.archive, 0o644)
	f.write(filepath.Join(dir, "checksums.txt"), []byte(f.archiveSum+"  "+f.asset+"\n"), 0o644)
	if npm {
		pkg := tarGz(f.t, "package/lib/release-checksums.txt", []byte(f.npmPinned+"  "+f.asset+"\n"))
		f.write(filepath.Join(f.registry, "@reliantlabs", "forge", "-", "forge-"+strings.TrimPrefix(f.version, "v")+".tgz"), pkg, 0o644)
	}
}

// fake puts an executable named name on the front of the script's PATH.
func (f *forgeShFixture) fake(name, body string) {
	f.write(filepath.Join(f.bin, name), []byte("#!/bin/sh\n"+body), 0o755)
}

// run runs `sh scripts/forge.sh args...` in the project.
func (f *forgeShFixture) run(env []string, args ...string) (stdout, stderr string, code int) {
	f.t.Helper()
	cmd := exec.Command("sh", append([]string{"scripts/forge.sh"}, args...)...)
	cmd.Dir = f.project
	cmd.Env = append(os.Environ(),
		"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HOME="+f.t.TempDir(),
		"FORGE_BIN=", "FORGE_PIN=", "FORGE_REQUIRE_SIGNATURE=",
		"FORGE_PINNED_CACHE="+f.cache,
		"FORGE_RELEASE_BASE_URL=file://"+f.releases,
		"FORGE_NPM_REGISTRY=file://"+f.registry,
	)
	cmd.Env = append(cmd.Env, env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		f.t.Fatal(err)
	}
	return out.String(), errb.String(), code
}

func (f *forgeShFixture) cached() string {
	return filepath.Join(f.cache, f.version, runtime.GOOS+"-"+runtime.GOARCH, f.exe)
}

func tarGz(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The release is verified against the checksums signed into the npm
// package, cached where forge keeps pinned forges, and exec'd: forge's own
// exit status reaches the caller. A second run needs no network.
func TestForgeSh_RunsTheSignedRelease(t *testing.T) {
	t.Parallel()
	f := newForgeShFixture(t, "v9.9.9")
	f.publish(true)
	out, errOut, code := f.run([]string{"FAKE_EXIT=3"}, "lint", "--quiet")
	if code != 3 || out != "release forge lint --quiet\n" {
		t.Fatalf("want the release's output and its exit 3, got %d %q\nstderr: %s", code, out, errOut)
	}
	if !strings.Contains(errOut, "downloading forge v9.9.9 ("+f.asset) || strings.Contains(errOut, "warning") {
		t.Errorf("want one download notice and no warning on stderr, got %q", errOut)
	}
	if _, err := os.Stat(f.cached()); err != nil {
		t.Fatalf("the release is not cached where forge's hand-off looks: %v", err)
	}
	if err := os.RemoveAll(f.releases); err != nil {
		t.Fatal(err)
	}
	out, errOut, code = f.run(nil, "version")
	if code != 0 || out != "release forge version\n" || errOut != "" {
		t.Fatalf("a cached release must run with no download, got %d %q %q", code, out, errOut)
	}
	if out, _, code := f.run(nil, "--path"); code != 0 || out != f.cached()+"\n" {
		t.Fatalf("--path: got %d %q, want %s", code, out, f.cached())
	}
}

// An archive that does not match the signed checksums is never installed,
// and the run never falls back to building forge.
func TestForgeSh_RefusesATamperedRelease(t *testing.T) {
	t.Parallel()
	f := newForgeShFixture(t, "v9.9.9")
	f.npmPinned = strings.Repeat("0", 64)
	f.publish(true)
	f.fake("go", "echo go must not run >&2\nexit 9\n")
	_, errOut, code := f.run(nil, "version")
	if code != 1 || !strings.Contains(errOut, "sha256 mismatch for "+f.asset) || strings.Contains(errOut, "go must not run") {
		t.Fatalf("want a refused install, got %d %q", code, errOut)
	}
	if _, err := os.Stat(f.cached()); !os.IsNotExist(err) {
		t.Fatalf("a refused release must not be cached: %v", err)
	}
}

// With no signed checksums to be had, the release's own checksums.txt
// verifies the archive, with a warning; FORGE_REQUIRE_SIGNATURE=1 refuses.
func TestForgeSh_UnsignedChecksumsWarnOrRefuse(t *testing.T) {
	t.Parallel()
	f := newForgeShFixture(t, "v9.9.9")
	f.publish(false)
	if _, errOut, code := f.run([]string{"FORGE_REQUIRE_SIGNATURE=1"}, "version"); code != 1 || !strings.Contains(errOut, "FORGE_REQUIRE_SIGNATURE=1 refuses") {
		t.Fatalf("FORGE_REQUIRE_SIGNATURE=1 must refuse, got %d %q", code, errOut)
	}
	out, errOut, code := f.run(nil, "version")
	if code != 0 || out != "release forge version\n" || !strings.Contains(errOut, "cannot detect a tampered release") {
		t.Fatalf("want the release with a warning, got %d %q %q", code, out, errOut)
	}
}

// A version no release serves — a pseudo-version, or a release with no
// binary for this platform — is built with `go install` into the same cache,
// saying why.
func TestForgeSh_BuildsWhatNoReleaseServes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, version, why string }{
		{"pseudo-version", "v1.14.1-0.20261130120000-abcdefabcdef", "is a pseudo-version"},
		{"no asset", "v9.9.9", "could not download"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newForgeShFixture(t, tc.version)
			log := filepath.Join(t.TempDir(), "go.log")
			f.fake("go", fmt.Sprintf(`echo "$* GOBIN=$GOBIN GOFLAGS=$GOFLAGS" >%q
printf '#!/bin/sh\necho "built forge $*"\n' >"$GOBIN/forge"
chmod 755 "$GOBIN/forge"
`, log))
			out, errOut, code := f.run(nil, "version")
			if code != 0 || out != "built forge version\n" || !strings.Contains(errOut, tc.why) || !strings.Contains(errOut, "building forge "+tc.version+" from source") {
				t.Fatalf("want a build, said why, got %d %q %q", code, out, errOut)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			want := "install github.com/reliant-labs/forge/cmd/forge@" + tc.version + " GOBIN="
			gobin, flags, ok := strings.Cut(strings.TrimPrefix(string(got), want), " GOFLAGS=")
			entry := filepath.Join(f.cache, tc.version, runtime.GOOS+"-"+runtime.GOARCH)
			if !strings.HasPrefix(string(got), want) || !ok || filepath.Dir(gobin) != entry || !strings.HasPrefix(filepath.Base(gobin), ".stage.") || strings.TrimSpace(flags) != "-trimpath" {
				t.Fatalf("go was asked %q, want %q with a staging GOBIN beneath %q and GOFLAGS=-trimpath", got, want, entry)
			}
			if _, err := os.Stat(f.cached()); err != nil {
				t.Fatalf("the build is not cached: %v", err)
			}
		})
	}
}

// curl 8.14.1 exits 0 on a failed download when --retry is set. A download
// that left no file is still a failed one: the pin is built from source.
func TestForgeSh_ACurlThatHidesAFailedDownloadStillBuilds(t *testing.T) {
	t.Parallel()
	f := newForgeShFixture(t, "v9.9.9")
	f.fake("curl", "exit 0\n")
	f.fake("go", `printf '#!/bin/sh\necho "built forge $*"\n' >"$GOBIN/forge"
chmod 755 "$GOBIN/forge"
`)
	out, errOut, code := f.run(nil, "version")
	if code != 0 || out != "built forge version\n" || !strings.Contains(errOut, "could not download") {
		t.Fatalf("want a build, said why, got %d %q %q", code, out, errOut)
	}
}

// FORGE_BIN wins; a pin naming no published forge runs the forge on PATH.
func TestForgeSh_OverridesAndUnpublishedPins(t *testing.T) {
	t.Parallel()
	f := newForgeShFixture(t, "dev")
	f.fake("forge", "echo \"path forge $*\"\n")
	if out, errOut, code := f.run(nil, "lint"); code != 0 || out != "path forge lint\n" {
		t.Fatalf("a dev pin must run the forge on PATH, got %d %q %q", code, out, errOut)
	}
	f.fake("mine", "echo \"my forge $*\"\n")
	if out, errOut, code := f.run([]string{"FORGE_BIN=" + filepath.Join(f.bin, "mine")}, "lint"); code != 0 || out != "my forge lint\n" {
		t.Fatalf("FORGE_BIN must win, got %d %q %q", code, out, errOut)
	}
	f.version = "v9.9.9"
	f.publish(true)
	if out, errOut, code := f.run([]string{"FORGE_PIN=v9.9.9"}, "lint"); code != 0 || out != "release forge lint\n" {
		t.Fatalf("FORGE_PIN must override forge.yaml's pin, got %d %q %q", code, out, errOut)
	}
}

// A cache entry is never replaced: when another run publishes the pin while
// this one downloads or builds it (simulated by the fake curl or go writing
// the entry first), this run keeps that binary, runs it, and leaves no staging
// directory behind. Replacing it could swap out a forge another process is
// running, which forge's own hand-off (internal/forgedelegate) never does.
func TestForgeSh_NeverReplacesAPublishedEntry(t *testing.T) {
	t.Parallel()
	const winner = "#!/bin/sh\necho \"winner forge $*\"\n"
	for _, tc := range []struct{ name, version string }{
		{"release", "v9.9.9"},
		{"build", "v1.14.1-0.20261130120000-abcdefabcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newForgeShFixture(t, tc.version)
			f.publish(true)
			entry := filepath.Dir(f.cached())
			src := filepath.Join(t.TempDir(), "winner")
			f.write(src, []byte(winner), 0o755)
			publishFirst := fmt.Sprintf("mkdir -p %q && cp %q %q\n", entry, src, f.cached())
			curl := mustLookPath(t, "curl")
			f.fake("curl", "\""+curl+"\" \"$@\" || exit $?\ncase \"$*\" in *"+f.asset+"*) "+publishFirst+";; esac\n")
			f.fake("go", publishFirst+"printf '#!/bin/sh\\necho \"loser forge $*\"\\n' >\"$GOBIN/forge\"\nchmod 755 \"$GOBIN/forge\"\n")
			out, errOut, code := f.run(nil, "version")
			if code != 0 || out != "winner forge version\n" {
				t.Fatalf("want the entry the other run published, got %d %q\nstderr: %s", code, out, errOut)
			}
			if got, err := os.ReadFile(f.cached()); err != nil || string(got) != winner {
				t.Fatalf("the published entry was replaced: %q, %v", got, err)
			}
			left, err := filepath.Glob(filepath.Join(entry, ".stage.*"))
			if err != nil || len(left) != 0 {
				t.Fatalf("staging left behind: %v %v", left, err)
			}
		})
	}
}
