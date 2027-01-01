// Package libkcl supplies KCL's native runtime to the loader, in a directory
// no other build of KCL ever writes to.
//
// kcl-lang.io/lib/go/native installs libkcl into ONE directory
// ($KCL_LIB_HOME, else <user cache dir>/kcl) and dlopens it from there,
// rewriting it whenever its kcl.version names another release. Every forge,
// kcl CLI and kcl-go program on a machine shares that directory, so a forge on
// one KCL release overwrote another's library between that forge's install
// and its dlopen, and a render ran on the wrong KCL (forge bug 1412da5b: the
// loaded version flipped between 0.13.3 and 0.13.4 within two minutes).
//
// Provide therefore never lets the loader near the shared directory. It
// places the library in its own entry beneath it,
//
//	<KCL_LIB_HOME or <user cache dir>/kcl>/libkcl@<version>-<goos>-<goarch>-<sha256 prefix>
//
// keyed by the sha256 of the exact bytes this forge loads, writes it there
// atomically (a temp file renamed into place, so racing forges only ever
// rename identical bytes over each other), re-hashes the file on disk, and
// points the loader at that entry (KCL_LIB_HOME, for the load only). The
// entry's kcl.version already matches, so the loader finds its install done
// and loads the verified file; two forges pinned to different libraries
// never share a file. The shared directory and any older entries are left
// alone: another forge may be loading them.
//
// The bytes come from the first of:
//
//  1. the embedded copy: a plain `go build`, `go install` or `go run` of
//     forge carries it (kcl-lang.io/lib/go/lib); its own sha256 keys the
//     entry;
//  2. $FORGE_LIBKCL, a path to the library itself, for a machine with no
//     network (air-gapped, a locked-down CI image);
//  3. the entry itself, installed by an earlier forge with the same pin;
//  4. forge's tool cache (internal/toolfetch.LibKCL): downloaded once from
//     the kcl-lang/kcl release, the same bytes kcl-lang.io/lib embeds.
//
// Every source but the embedded copy must hash to the sha256 compiled into
// forge for this platform (toolfetch.LibKCL.BinaryChecksums), and the file
// the loader opens is checked against it again once in place: a substituted,
// truncated or foreign library is reinstalled or refused, never loaded.
//
// Only a command that evaluates KCL reaches Provide (internal/kclplugin's
// install, the one entry into the native runtime), so `forge mcp`, `forge
// skill load` and every lint lane without KCL never download anything.
//
//forge:exclude-contract: a process-wide hook that runs once before the native KCL runtime loads, not an injected application component
package libkcl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"kcl-lang.io/lib/go/install"
	lib "kcl-lang.io/lib/go/lib"
	lazypath "kcl-lang.io/lib/go/path"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/toolfetch"
)

// EnvPath names a libkcl file to load instead of downloading one: the
// library itself (libkcl.so, libkcl.dylib or kcl.dll), as extracted from
// its kcl-lib-<version>-<goos>-<goarch> archive. It must hash to the
// sha256 forge pins for this platform.
const EnvPath = "FORGE_LIBKCL"

// envLibHome is the directory kcl-lang.io/lib/go/native installs into and
// loads from. Provide points it at this forge's entry for the load.
const envLibHome = "KCL_LIB_HOME"

// Source says where Provide found the library.
type Source string

const (
	// SourceEmbedded is the copy compiled into forge.
	SourceEmbedded Source = "embedded"
	// SourceEnv is the file $FORGE_LIBKCL names.
	SourceEnv Source = "env"
	// SourceInstalled is this pin's entry, installed by an earlier forge.
	SourceInstalled Source = "installed"
	// SourceCache is forge's tool cache (downloaded on first use).
	SourceCache Source = "cache"
)

var (
	mu sync.Mutex
	// provided is where the bytes Provide handed the loader came from, ""
	// until it has.
	provided Source
	// restoreEnv puts KCL_LIB_HOME back as it was before Provide; nil once
	// it has, or before Provide.
	restoreEnv func()
)

// Provide places the native KCL runtime this forge pins in its own
// verified directory and points the loader at it, fetching it on first use
// when this forge does not embed it, and reports where it came from. Call it
// before the first native KCL call and Release once the loader has loaded;
// it is a no-op once it has succeeded. An error names the fix, and leaves
// nothing for the loader to load.
func Provide(ctx context.Context) (Source, error) {
	mu.Lock()
	defer mu.Unlock()
	if provided != "" {
		return provided, nil
	}
	p := defaultProvider()
	data, src, dir, err := p.provide(ctx)
	if err != nil {
		return "", err
	}
	prev, had := os.LookupEnv(envLibHome)
	if err := os.Setenv(envLibHome, dir); err != nil {
		return "", fmt.Errorf("point the KCL loader at %s: %w", dir, err)
	}
	restoreEnv = func() {
		if had {
			_ = os.Setenv(envLibHome, prev)
		} else {
			_ = os.Unsetenv(envLibHome)
		}
	}
	lib.CliLib = data
	provided = src
	return src, nil
}

// Release undoes what Provide set up for the load, once the loader has
// loaded: kcl-lang.io/lib reads lib.CliLib and KCL_LIB_HOME only then. It
// drops downloaded bytes (an embedded copy stays) and restores KCL_LIB_HOME,
// so a kcl CLI forge runs later never sees, nor rewrites, forge's entry.
func Release() {
	mu.Lock()
	defer mu.Unlock()
	if provided != "" && provided != SourceEmbedded {
		lib.CliLib = nil
	}
	if restoreEnv != nil {
		restoreEnv()
		restoreEnv = nil
	}
}

// provider is Provide's decision, with every input injectable.
type provider struct {
	goos, goarch string
	// version is the KCL version kcl-lang.io/lib was built for
	// (install.KCL_VERSION): what its kcl.version file records.
	version string
	tool    toolfetch.Tool
	// embedded is the library compiled into forge, empty in a no_libembed
	// build.
	embedded []byte
	getenv   func(string) string
	// root is the directory the entries live under, or an error when it
	// cannot be resolved.
	root func() (string, error)
	// fetch installs tool in forge's tool cache and returns the path.
	fetch func(ctx context.Context, t toolfetch.Tool) (string, error)
	// url is where fetch downloads from, for the error message.
	url func(t toolfetch.Tool) string
	// readFile reads a library or a kcl.version, and rename moves a verified
	// temp file into the entry.
	readFile func(path string) ([]byte, error)
	rename   func(oldpath, newpath string) error
	// transient reports a refusal that ends once another process lets go of
	// the file (see settle).
	transient func(error) bool
}

func defaultProvider() *provider {
	return &provider{
		goos: runtime.GOOS, goarch: runtime.GOARCH,
		version: install.KCL_VERSION, tool: toolfetch.LibKCL,
		embedded: lib.CliLib,
		getenv:   os.Getenv,
		root:     NativeRoot,
		fetch: func(ctx context.Context, t toolfetch.Tool) (string, error) {
			path, _, err := toolfetch.Ensure(ctx, t)
			return path, err
		},
		url:       func(t toolfetch.Tool) string { return toolfetch.New().URL(t) },
		readFile:  os.ReadFile,
		rename:    os.Rename,
		transient: atomicfile.Transient,
	}
}

// NativeRoot is the directory forge's libkcl entries live under: where
// kcl-lang.io/lib/go/native would install the library itself,
// $KCL_LIB_HOME, else <user cache dir>/kcl (its loader.go).
func NativeRoot() (string, error) {
	if v := os.Getenv(envLibHome); v != "" {
		return v, nil
	}
	home, err := lazypath.CacheHomeWithError()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "kcl"), nil
}

func (p *provider) platform() string { return p.goos + "/" + p.goarch }

// file is the name the loader dlopens in its directory
// (kcl-lang.io/lib/go/native's libObjectName).
func (p *provider) file() string {
	switch p.goos {
	case "darwin":
		return "libkcl.dylib"
	case "windows":
		return "kcl.dll"
	default:
		return "libkcl.so"
	}
}

// pin is the sha256 forge compiled in for this platform's library.
func (p *provider) pin() (string, bool) {
	sum, ok := p.tool.BinaryChecksums[p.tool.Asset(p.goos, p.goarch)]
	return sum, ok
}

// versionRecord is what kcl-lang.io/lib's kcl.version holds for a library
// it need not reinstall (install.getVersion).
func (p *provider) versionRecord() string {
	return fmt.Sprintf("%s-%s-%s", p.version, p.goos, p.goarch)
}

// entryName is the directory one library is installed in: the release and
// platform for a reader, and the sha256 that makes it this library's alone.
func (p *provider) entryName(sum string) string {
	return fmt.Sprintf("libkcl@%s-%s-%s-%s", p.version, p.goos, p.goarch, sum[:16])
}

func (p *provider) provide(ctx context.Context) ([]byte, Source, string, error) {
	c, err := p.choose(ctx)
	if err != nil {
		return nil, "", "", err
	}
	dir := filepath.Join(c.root, p.entryName(c.want))
	if err := p.place(dir, c.data, c.want); err != nil {
		return nil, "", "", fmt.Errorf("install libkcl %s in %s: %w\n"+
			"  fix: make %s writable, or set %s to a writable directory; remove %s if the error persists",
			p.version, dir, err, c.root, envLibHome, dir)
	}
	return c.data, c.src, dir, nil
}

// choice is the library to load, where it came from, the sha256 it must
// have, and the root its entry goes under.
type choice struct {
	data       []byte
	src        Source
	want, root string
}

func (p *provider) choose(ctx context.Context) (choice, error) {
	if len(p.embedded) > 0 {
		h := sha256.Sum256(p.embedded)
		root, err := p.resolveRoot()
		if err != nil {
			return choice{}, err
		}
		return choice{p.embedded, SourceEmbedded, hex.EncodeToString(h[:]), root}, nil
	}
	if p.version != p.tool.Version {
		// A kcl-lang.io/lib bump that left toolfetch.LibKCL behind; the
		// tests catch it first, this keeps a release from loading a library
		// built for another runtime.
		return choice{}, fmt.Errorf("this forge was built with kcl-lang.io/lib %s but pins libkcl %s; "+
			"it cannot load KCL's native runtime.\n  fix: use a forge built from source (`go install github.com/reliant-labs/forge/cmd/forge@<version>`), which embeds it, and report this build",
			p.version, p.tool.Version)
	}
	want, ok := p.pin()
	if !ok {
		return choice{}, fmt.Errorf("this forge does not embed KCL's native runtime, and kcl-lang/kcl %s publishes none for %s that forge has a checksum for.\n"+
			"  fix: use a forge built from source on this platform (`go install github.com/reliant-labs/forge/cmd/forge@<version>`), which embeds it",
			p.tool.Version, p.platform())
	}
	root, err := p.resolveRoot()
	if err != nil {
		return choice{}, err
	}

	if path := strings.TrimSpace(p.getenv(EnvPath)); path != "" {
		data, err := p.readVerified(path, want)
		if err != nil {
			return choice{}, fmt.Errorf("%s=%s: %w\n  fix: point %s at the %s inside %s, or unset it to download that file",
				EnvPath, path, err, EnvPath, p.tool.Binary(p.goos), p.url(p.tool))
		}
		return choice{data, SourceEnv, want, root}, nil
	}

	installed := filepath.Join(root, p.entryName(want), p.file())
	var data []byte
	readInstalled := func() error {
		var err error
		data, err = p.readVerified(installed, want)
		return err
	}
	if err := p.settle(readInstalled); err == nil {
		return choice{data, SourceInstalled, want, root}, nil
	}

	path, err := p.fetch(ctx, p.tool)
	if err != nil {
		return choice{}, fmt.Errorf("this forge does not embed KCL's native runtime (libkcl %s for %s), and installing it failed: %w\n"+
			"  fix: retry with network access (FORGE_TOOLS_MIRROR serves it from a mirror of github.com), "+
			"or install it ahead with `forge tools install libkcl`, "+
			"or download %s elsewhere, extract %s, and set %s to its path",
			p.tool.Version, p.platform(), err, p.url(p.tool), p.tool.Binary(p.goos), EnvPath)
	}
	data, err = p.readVerified(path, want)
	if err != nil {
		return choice{}, fmt.Errorf("libkcl %s in forge's tool cache: %w", p.tool.Version, err)
	}
	return choice{data, SourceCache, want, root}, nil
}

func (p *provider) resolveRoot() (string, error) {
	root, err := p.root()
	if err == nil && root == "" {
		err = errors.New("no directory")
	}
	if err != nil {
		return "", fmt.Errorf("resolve the directory KCL's native runtime is installed in: %w\n  fix: set %s to a writable directory", err, envLibHome)
	}
	return filepath.Abs(root)
}

// place makes dir an entry the loader loads data from without writing a
// byte: the library, verified against want, and a kcl.version naming this
// release. Each file is written to a temp file and renamed into place, and
// only when what is there is wrong, so concurrent forges with this pin only
// ever rename identical bytes over each other, and a library another
// process has loaded is never rewritten. The library is hashed again once
// in place: the file the loader opens is the one this forge verified.
func (p *provider) place(dir string, data []byte, want string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- the loader's own install layout; it creates its dir 0777
		return err
	}
	libPath := filepath.Join(dir, p.file())
	verifyLib := func() error { _, err := p.readVerified(libPath, want); return err }
	// 0755 is how the loader writes it: the dynamic linker maps it
	// executable.
	if err := p.ensure(dir, libPath, data, 0o755, verifyLib); err != nil {
		return err
	}
	versionPath := filepath.Join(dir, "kcl.version")
	verifyVersion := func() error {
		got, err := p.readFile(versionPath)
		if err == nil && string(got) != p.versionRecord() {
			err = fmt.Errorf("%s names %q", versionPath, got)
		}
		return err
	}
	if err := p.ensure(dir, versionPath, []byte(p.versionRecord()), 0o644, verifyVersion); err != nil {
		return err
	}
	if err := p.settle(verifyLib); err != nil {
		return fmt.Errorf("refusing to load it: %w", err)
	}
	return nil
}

// ensure writes data to path in dir unless verify finds it there already. A
// write that fails is still a success once verify passes: a concurrent forge
// renamed the same bytes into place first (Windows refuses to replace a
// loaded DLL).
func (p *provider) ensure(dir, path string, data []byte, mode os.FileMode, verify func() error) error {
	return p.settle(func() error {
		if err := verify(); err == nil || p.transient(err) {
			return err
		}
		err := p.writeAtomic(dir, path, data, mode)
		if err != nil && verify() == nil {
			return nil
		}
		return err
	})
}

// settleBudget bounds how long settle waits for other processes.
const settleBudget = 2 * time.Second

// settle runs step until it succeeds, fails for good, or settleBudget is
// spent. Windows refuses to rename over a file another process is reading,
// and to open one another process is replacing: with several forges
// installing one entry, either can hit any of them, for an instant.
func (p *provider) settle(step func() error) error {
	deadline := time.Now().Add(settleBudget)
	for delay := time.Millisecond; ; delay = min(2*delay, 50*time.Millisecond) {
		err := step()
		if err == nil || !p.transient(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
	}
}

// writeAtomic writes data to a fresh temp file in dir and renames it to
// path, so no reader ever sees a partial file. It does not fsync: a library
// a crash leaves torn fails the next Provide's hash and is rewritten.
func (p *provider) writeAtomic(dir, path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, mode)
	}
	if werr == nil {
		werr = p.rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// errMismatch is a library whose sha256 is not the pinned one.
var errMismatch = errors.New("sha256 mismatch")

// readVerified reads path and checks the bytes it read against want.
func (p *provider) readVerified(path, want string) ([]byte, error) {
	data, err := p.readFile(path)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(data)
	if got := hex.EncodeToString(h[:]); got != want {
		return nil, fmt.Errorf("%w: %s is %s, but forge pins %s for libkcl %s on %s",
			errMismatch, path, got, want, p.version, p.platform())
	}
	return data, nil
}
