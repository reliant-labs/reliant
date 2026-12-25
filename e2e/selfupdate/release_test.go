// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/cliupdate"
)

// The two builds: the same code, stamped as two releases.
const (
	oldVersion = "90.0.1"
	newVersion = "90.0.2"
)

// maxArchive is forge's download limit (selfupdate.DefaultMaxDownload).
const maxArchive = 512 << 20

// built is what every test shares, made once per test process: the installed
// build and the release archive of the next one.
var built struct {
	once    sync.Once
	err     error
	dir     string
	old     string // the binary of oldVersion
	archive string // the release archive of newVersion
	sum     string // its sha256
}

func TestMain(m *testing.M) {
	code := m.Run()
	if built.dir != "" {
		_ = os.RemoveAll(built.dir)
	}
	os.Exit(code)
}

func buildOnce(t *testing.T) {
	t.Helper()
	built.once.Do(func() { built.err = buildAll() })
	if built.err != nil {
		t.Fatal(built.err)
	}
}

// build compiles the reliant whose source is at root to out, as version.
func build(root, version, out string) error {
	const stamp = "github.com/reliant-labs/reliant/internal/version."
	// The release's flags, less its profile: pgo=auto would compile every
	// package again, for speed no test here measures.
	cmd := exec.Command("go", "build", "-tags", "selfupdate_e2e", "-buildvcs=false", "-pgo=off",
		"-ldflags", "-s -w -X "+stamp+"Version="+version, "-o", out, "./cmd/reliant")
	cmd.Dir, cmd.Env = root, append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %w\n%s", version, err, b)
	}
	return nil
}

func buildAll() error {
	dir, err := os.MkdirTemp("", "reliant-selfupdate-e2e-")
	if err != nil {
		return err
	}
	built.dir = dir
	built.old = filepath.Join(dir, "reliant-"+oldVersion)
	if err := build("../..", oldVersion, built.old); err != nil {
		return err
	}
	next := filepath.Join(dir, "reliant-"+newVersion)
	if err := build("../..", newVersion, next); err != nil {
		return err
	}
	built.archive = filepath.Join(dir, "next.tar.gz")
	built.sum, err = writeArchive(built.archive, next)
	_ = os.Remove(next)
	return err
}

// writeArchive writes the release archive holding the program at binary, and
// returns its sha256.
func writeArchive(path, binary string) (string, error) {
	in, err := os.Open(binary)
	if err != nil {
		return "", err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return "", err
	}
	out, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer out.Close()
	hash := sha256.New()
	// Stored, not compressed: the race detector makes compressing hundreds of
	// megabytes take minutes.
	gz, err := gzip.NewWriterLevel(io.MultiWriter(out, hash), gzip.NoCompression)
	if err != nil {
		return "", err
	}
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: cliupdate.Binary, Mode: 0o755, Size: info.Size(), Typeflag: tar.TypeReg}); err != nil {
		return "", err
	}
	if _, err := io.Copy(tw, in); err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	if info, err := out.Stat(); err != nil || info.Size() > maxArchive {
		return "", fmt.Errorf("the stored archive is over forge's %d-byte download limit (%v): compress it", maxArchive, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// variant is how the published release behaves.
type variant int

const (
	// good is the new build.
	good variant = iota
	// hang is the new build, which never gets confirmed: the gateway refuses
	// every registration it makes, so the watchdog reverts it.
	hang
	// crash is the new build, which exits with code 3 in `daemon start`,
	// after selfupdate.Boot and before its runtime. Its `version` probe
	// succeeds.
	crash
	// noexec passes its probe and then cannot be exec'd: execve(2) itself
	// fails, with ENOENT. It is a script whose interpreter is a link that its
	// own probe removes, so neither forge nor the daemon is told to fail.
	noexec
)

// releases is the channel: a TLS server with the manifest and its files.
// Until publish it offers only the installed version, which is no update.
type releases struct {
	srv     *httptest.Server
	mu      sync.Mutex
	version string
	archive string
	sum     string
}

func startReleases(t *testing.T) *releases {
	t.Helper()
	r := &releases{version: oldVersion, archive: built.archive, sum: built.sum}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *releases) manifestURL() string { return r.srv.URL + "/daemon-channels.json" }

// writeCA writes the server's certificate where the daemon reads it.
func (r *releases) writeCA(path string) error {
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.srv.Certificate().Raw}), 0o600)
}

func (r *releases) offer(version, archive, sum string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version, r.archive, r.sum = version, archive, sum
}

func (r *releases) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	version, archive, sum := r.version, r.archive, r.sum
	r.mu.Unlock()
	name := fmt.Sprintf("%s_%s_%s.tar.gz", cliupdate.Binary, runtime.GOOS, runtime.GOARCH)
	base := r.srv.URL + "/cli/v" + version + "/"
	switch {
	case req.URL.Path == "/daemon-channels.json":
		fmt.Fprintf(w, `{"schema": 1, "repository": %q, "channels": {"latest": {
			"version": %q, "tag": %q, "commit": "c",
			"checksums": {"url": %q}, "bundle": {"url": %q}, "platforms": {%q: {"url": %q}}}}}`,
			cliupdate.Repository, version, "v"+version,
			base+"checksums.txt", base+cliupdate.SignatureAsset, runtime.GOOS+"/"+runtime.GOARCH, base+name)
	case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
		fmt.Fprintf(w, "%s  %s\n", sum, name)
	case strings.HasSuffix(req.URL.Path, "/"+cliupdate.SignatureAsset):
		_, _ = io.WriteString(w, "{}")
	case strings.HasSuffix(req.URL.Path, "/"+name):
		http.ServeFile(w, req, archive)
	default:
		http.NotFound(w, req)
	}
}

// publish offers newVersion on the channel, behaving as v says. The daemon
// looks four times a second.
func (d *daemon) publish(v variant) {
	d.t.Helper()
	archive, sum := built.archive, built.sum
	switch v {
	case good:
	case hang:
		d.gateway.refuseBuild(newVersion)
	case crash:
		if err := os.WriteFile(d.crashFile(), []byte(newVersion), 0o600); err != nil {
			d.t.Fatal(err)
		}
	case noexec:
		interpreter := filepath.Join(d.root, "noexec-sh")
		if err := os.Symlink("/bin/sh", interpreter); err != nil {
			d.t.Fatal(err)
		}
		script := filepath.Join(d.root, "noexec")
		body := fmt.Sprintf("#!%s\nrm -f '%s'\necho 'reliant version %s'\n", interpreter, interpreter, newVersion)
		if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
			d.t.Fatal(err)
		}
		archive = script + ".tar.gz"
		var err error
		if sum, err = writeArchive(archive, script); err != nil {
			d.t.Fatal(err)
		}
	default:
		d.t.Fatalf("no variant %d", v)
	}
	d.releases.offer(newVersion, archive, sum)
}
