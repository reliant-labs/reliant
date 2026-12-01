package forgedelegate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const releasePin = "v1.14.0"

// tarGz is a .tar.gz holding files (name to contents).
func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// releaseServer serves one forge release and its npm package, as GitHub and
// the npm registry lay them out. Its fields are the knobs the tests turn.
type releaseServer struct {
	*httptest.Server
	asset    string
	archive  []byte
	exe      []byte
	signed   string // the npm package's release-checksums.txt
	unsigned string // the release's checksums.txt
	noNPM    bool   // the npm package 404s
	noAsset  bool   // the archive 404s
	noSums   bool   // the release's checksums.txt 404s

	mu   sync.Mutex
	hits []string
}

func newReleaseServer(t *testing.T, goos, goarch string) *releaseServer {
	t.Helper()
	s := &releaseServer{asset: "forge_" + goos + "_" + goarch + ".tar.gz", exe: []byte("#!/bin/sh\necho forge version " + releasePin + "\n")}
	s.archive = tarGz(t, map[string]string{exeNameFor(goos): string(s.exe), "LICENSE": "license"})
	line := sha(s.archive) + "  " + s.asset + "\n"
	s.signed = strings.Repeat("0", 64) + "  forge_other_arch.tar.gz\n" + line
	s.unsigned = line
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits = append(s.hits, r.URL.Path)
		s.mu.Unlock()
		switch r.URL.Path {
		case "/releases/download/" + releasePin + "/" + s.asset:
			if s.noAsset {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(s.archive)
		case "/releases/download/" + releasePin + "/checksums.txt":
			if s.noSums {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(s.unsigned))
		case "/npm/@reliantlabs/forge/-/forge-" + strings.TrimPrefix(releasePin, "v") + ".tgz":
			if s.noNPM {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(tarGz(t, map[string]string{
				"package/package.json":              "{}",
				"package/lib/release-checksums.txt": s.signed,
				"package/lib/install.js":            "",
				"package/bin/forge.js":              "",
			}))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *releaseServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...)
}

func (s *releaseServer) release(goos, goarch string, log io.Writer) *Release {
	return &Release{BaseURL: s.URL + "/releases", Registry: s.URL + "/npm", Client: s.Client(), GOOS: goos, GOARCH: goarch, Log: log}
}

// thisPlatform is the running platform, which Pinned's cache entry is keyed
// by; a test of Pinned skips where releases ship no binary.
func thisPlatform(t *testing.T) (string, string) {
	t.Helper()
	if !releasePlatforms[runtime.GOOS+"/"+runtime.GOARCH] {
		t.Skipf("forge releases ship no binary for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return runtime.GOOS, runtime.GOARCH
}

// A released pin is downloaded, verified against the checksums signed for it
// (the npm package), and cached where scripts/forge.sh looks for it; nothing
// is built and no heavy slot is taken. The next request is a cache hit.
func TestPinned_ReleasePinIsDownloadedNotBuilt(t *testing.T) {
	goos, goarch := thisPlatform(t)
	srv := newReleaseServer(t, goos, goarch)
	cache := t.TempDir()
	t.Setenv(CacheDirEnv, cache)
	var log bytes.Buffer
	var installs []string
	r := &Resolver{
		Log:     &log,
		Fetch:   srv.release(goos, goarch, &log).Fetch,
		Install: fakeInstall(t, &installs),
		Slot: func(context.Context, string) (func(), error) {
			t.Error("a download took a heavy slot")
			return func() {}, nil
		},
	}
	res, err := r.Pinned(context.Background(), t.TempDir(), releasePin)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != KindDownloaded || len(installs) != 0 {
		t.Fatalf("kind %q, installs %v; want a download and no build", res.Kind, installs)
	}
	// The layout scripts/forge.sh shares: <cache>/<pin>/<goos>-<goarch>/forge.
	if want := filepath.Join(cache, releasePin, goos+"-"+goarch, exeName()); res.Path != want {
		t.Errorf("path %s, want %s", res.Path, want)
	}
	if got, err := os.ReadFile(res.Path); err != nil || !bytes.Equal(got, srv.exe) {
		t.Errorf("installed %q (%v), want the archive's executable", got, err)
	}
	if strings.Contains(log.String(), "warning") || !strings.Contains(log.String(), "downloading forge "+releasePin) {
		t.Errorf("log: %q", log.String())
	}
	entries, _ := os.ReadDir(filepath.Dir(res.Path))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) {
			t.Errorf("staging directory %s left behind", e.Name())
		}
	}

	before := len(srv.requests())
	again, err := r.Pinned(context.Background(), t.TempDir(), releasePin)
	if err != nil || again.Kind != KindCache || again.Path != res.Path || len(srv.requests()) != before {
		t.Errorf("second request: %+v, %v, %d new requests; want a cache hit", again, err, len(srv.requests())-before)
	}
}

// With no Fetch seam, Pinned configures the download from the environment
// the scripts and the npm launcher read.
func TestPinned_DefaultFetchReadsTheEnvironment(t *testing.T) {
	goos, goarch := thisPlatform(t)
	srv := newReleaseServer(t, goos, goarch)
	t.Setenv(CacheDirEnv, t.TempDir())
	t.Setenv(ReleaseBaseURLEnv, srv.URL+"/releases/")
	t.Setenv(NPMRegistryEnv, srv.URL+"/npm")
	t.Setenv(RequireSignatureEnv, "1")
	r := &Resolver{Install: func(context.Context, string, string) error { return errors.New("must not build") }}
	res, err := r.Pinned(context.Background(), t.TempDir(), releasePin)
	if err != nil || res.Kind != KindDownloaded {
		t.Fatalf("Pinned: %+v, %v", res, err)
	}

	t.Setenv(RequireSignatureEnv, "maybe")
	t.Setenv(CacheDirEnv, t.TempDir())
	if _, err := r.Pinned(context.Background(), t.TempDir(), releasePin); err == nil || !strings.Contains(err.Error(), RequireSignatureEnv) {
		t.Errorf("an unreadable %s: %v", RequireSignatureEnv, err)
	}
}

// A pin no release serves is built as before, and the log says why.
func TestPinned_NoReleaseFallsBackToABuild(t *testing.T) {
	goos, goarch := thisPlatform(t)
	for name, tc := range map[string]struct {
		pin   string
		setup func(*releaseServer)
		why   string
	}{
		"pseudo-version":            {pin: pin, why: "is a pseudo-version"},
		"not published":             {pin: releasePin, setup: func(s *releaseServer) { s.noAsset = true }, why: "could not download"},
		"nothing to verify against": {pin: releasePin, setup: func(s *releaseServer) { s.noNPM, s.noSums = true, true }, why: "could be downloaded to verify it"},
		"unreleasable tag":          {pin: "v1.14", why: "is not a release version"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newReleaseServer(t, goos, goarch)
			if tc.setup != nil {
				tc.setup(srv)
			}
			r, installs, log := newResolver(t)
			r.Slot = func(context.Context, string) (func(), error) { return func() {}, nil }
			r.Fetch = srv.release(goos, goarch, log).Fetch
			res, err := r.Pinned(context.Background(), t.TempDir(), tc.pin)
			if err != nil || res.Kind != KindBuilt || len(*installs) != 1 {
				t.Fatalf("Pinned: %+v, %v, installs %v; want a build", res, err, *installs)
			}
			if !strings.Contains(log.String(), "no release binary to download for forge "+tc.pin) || !strings.Contains(log.String(), tc.why) {
				t.Errorf("log does not say why it built: %q", log.String())
			}
			if tc.pin != releasePin && len(srv.requests()) != 0 {
				t.Errorf("a pin no release can serve still downloaded %v", srv.requests())
			}
		})
	}
}

// A download that does not match its signed checksum is refused, installs
// nothing, and is never answered with a build.
func TestPinned_ChecksumMismatchIsFinal(t *testing.T) {
	goos, goarch := thisPlatform(t)
	srv := newReleaseServer(t, goos, goarch)
	srv.signed = strings.Repeat("ab", 32) + "  " + srv.asset + "\n"
	r, installs, log := newResolver(t)
	r.Fetch = srv.release(goos, goarch, log).Fetch
	_, err := r.Pinned(context.Background(), t.TempDir(), releasePin)
	if !errors.Is(err, ErrChecksum) || errors.Is(err, ErrNoRelease) {
		t.Fatalf("err %v, want a checksum mismatch", err)
	}
	if len(*installs) != 0 {
		t.Errorf("built %v after a mismatch", *installs)
	}
	if !strings.Contains(err.Error(), "the checksums signed for "+releasePin) {
		t.Errorf("the error does not name the signed checksums: %v", err)
	}
	cache, _ := os.LookupEnv(CacheDirEnv)
	if _, err := os.Stat(filepath.Join(cache, releasePin, goos+"-"+goarch, exeName())); err == nil {
		t.Error("a binary was installed")
	}
}

// A checksums file that does not list the archive is a release that cannot
// be verified, not one that is missing: refused, never built instead.
func TestRelease_ChecksumsWithoutTheAsset(t *testing.T) {
	srv := newReleaseServer(t, "linux", "amd64")
	srv.signed = strings.Repeat("0", 64) + "  forge_other_arch.tar.gz\n"
	err := srv.release("linux", "amd64", nil).Fetch(context.Background(), releasePin, t.TempDir())
	if err == nil || errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "has no entry for "+srv.asset) {
		t.Errorf("err %v", err)
	}
}

// Without the npm package the release's own checksums.txt is used, with a
// warning; FORGE_REQUIRE_SIGNATURE refuses instead.
func TestRelease_UnsignedChecksumsWarnOrRefuse(t *testing.T) {
	srv := newReleaseServer(t, "linux", "amd64")
	srv.noNPM = true

	var log bytes.Buffer
	dir := t.TempDir()
	if err := srv.release("linux", "amd64", &log).Fetch(context.Background(), releasePin, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "warning: the checksums signed for "+releasePin) || !strings.Contains(log.String(), RequireSignatureEnv+"=1 refuses") {
		t.Errorf("no warning: %q", log.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "forge")); err != nil {
		t.Errorf("not installed: %v", err)
	}

	strict := srv.release("linux", "amd64", &log)
	strict.RequireSignature = true
	err := strict.Fetch(context.Background(), releasePin, t.TempDir())
	if err == nil || errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "refuses an unverified forge") {
		t.Errorf("strict: %v, want a refusal that is not a fallback", err)
	}
}

// An archive that verifies but holds no forge is an error, not a fallback.
func TestRelease_ArchiveWithoutForge(t *testing.T) {
	srv := newReleaseServer(t, "windows", "arm64")
	srv.archive = tarGz(t, map[string]string{"forge": "not the windows executable"})
	srv.signed = sha(srv.archive) + "  " + srv.asset + "\n"
	err := srv.release("windows", "arm64", nil).Fetch(context.Background(), releasePin, t.TempDir())
	if err == nil || errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "forge.exe") {
		t.Errorf("err %v, want an unpack error naming forge.exe", err)
	}
}

func TestRelease_UnsupportedPlatform(t *testing.T) {
	srv := newReleaseServer(t, "freebsd", "amd64")
	err := srv.release("freebsd", "amd64", nil).Fetch(context.Background(), releasePin, t.TempDir())
	if !errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "freebsd/amd64") || len(srv.requests()) != 0 {
		t.Errorf("err %v, requests %v", err, srv.requests())
	}
}

// Only https leaves this machine: a plain-http mirror is refused, and so is a
// redirect that downgrades to http.
func TestRelease_HTTPSOnly(t *testing.T) {
	r := &Release{BaseURL: "http://mirror.example/releases", Registry: "https://registry.example", GOOS: "linux", GOARCH: "amd64"}
	err := r.Fetch(context.Background(), releasePin, t.TempDir())
	if err == nil || errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "only https") {
		t.Errorf("plain-http mirror: %v", err)
	}
	for raw, ok := range map[string]bool{
		"https://github.com/x":   true,
		"http://127.0.0.1:8080/": true,
		"http://[::1]/":          true,
		"http://localhost/":      true,
		"http://github.com/x":    false,
		"ftp://127.0.0.1/":       false,
	} {
		u, _ := url.Parse(raw)
		if err := checkTransport(u); (err == nil) != ok {
			t.Errorf("checkTransport(%s) = %v, want ok=%v", raw, err, ok)
		}
	}
	down, _ := http.NewRequest(http.MethodGet, "http://evil.example/forge.tar.gz", nil)
	if err := checkRedirect(down, nil); err == nil {
		t.Error("a redirect to plain http was followed")
	}
	up, _ := http.NewRequest(http.MethodGet, "https://objects.githubusercontent.com/x", nil)
	if err := checkRedirect(up, make([]*http.Request, 10)); err == nil {
		t.Error("an eleventh redirect was followed")
	}
	if err := checkRedirect(up, nil); err != nil {
		t.Errorf("an https redirect was refused: %v", err)
	}
	if _, err := (&Release{}).parsed("::"); err == nil {
		t.Error("a malformed base URL was accepted")
	}
}

func TestUnreleased(t *testing.T) {
	for pin, want := range map[string]string{
		"v1.14.0":                               "",
		"v1.15.0-rc.1":                          "",
		"v0.1.46-0.20261018032013-ee3bded463bc": "pseudo-version",
		"v1.14.1-0.20261130221215-371bfe902a7e": "pseudo-version",
		"v1.14.0+dirty":                         "not a release",
		"v1.14":                                 "not a release",
		"dev":                                   "not a release",
		"1.14.0":                                "not a release",
	} {
		got := unreleased(pin)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("unreleased(%q) = %q, want %q", pin, got, want)
		}
	}
}

func TestDigestIn(t *testing.T) {
	sum := strings.Repeat("Ab", 32)
	file := fmt.Sprintf("# comment\n%s  forge_linux_arm64.tar.gz\n%s *forge_linux_amd64.tar.gz\n", strings.Repeat("0", 64), sum)
	if got := digestIn(file, "forge_linux_amd64.tar.gz"); got != strings.ToLower(sum) {
		t.Errorf("digestIn = %q", got)
	}
	if got := digestIn(file, "forge_darwin_arm64.tar.gz"); got != "" {
		t.Errorf("an absent asset = %q", got)
	}
}

func TestRequireSignature(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "no": false, "1": true, "TRUE": true, "yes": true} {
		if got, err := requireSignature(v); err != nil || got != want {
			t.Errorf("requireSignature(%q) = %v, %v", v, got, err)
		}
	}
	if _, err := requireSignature("2"); err == nil {
		t.Error("an unreadable value was accepted")
	}
}
