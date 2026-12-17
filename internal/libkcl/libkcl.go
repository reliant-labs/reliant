// Package libkcl supplies KCL's native runtime to a forge built without the
// embedded copy.
//
// kcl-lang.io/lib/go/lib embeds the platform's libkcl (~19 MB) with
// //go:embed, and kcl-lang.io/lib/go/native writes it out to an install
// directory and dlopens it the first time anything evaluates KCL. Built with
// `-tags no_libembed`, as forge's release archives are
// (scripts/build-release-assets.sh), lib.CliLib is empty and the native
// loader refuses to start. Provide fills it first, from the first of:
//
//  1. the embedded copy: a plain `go build`, `go install` or `go run` of
//     forge still carries it, and it always wins (nothing below runs);
//  2. $FORGE_LIBKCL, a path to the library itself, for a machine with no
//     network (air-gapped, a locked-down CI image);
//  3. the library the native loader already installed (KCL_LIB_HOME, else
//     <user cache dir>/kcl), when it is this KCL version's: an earlier forge,
//     embedded or not, put it there;
//  4. forge's tool cache (internal/toolfetch.LibKCL): downloaded once from
//     the kcl-lang/kcl release, the same bytes kcl-lang.io/lib embeds.
//
// Every source but the embedded copy is verified against the sha256
// compiled into forge for this platform (toolfetch.LibKCL.BinaryChecksums)
// before a byte of it is handed to the loader, so a substituted or
// truncated library is refused, never loaded. The loader then installs and
// loads it exactly as it does the embedded copy: same directory, same
// kcl.version, same dlopen.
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

	"kcl-lang.io/lib/go/install"
	lib "kcl-lang.io/lib/go/lib"
	lazypath "kcl-lang.io/lib/go/path"

	"github.com/reliant-labs/forge/internal/toolfetch"
)

// EnvPath names a libkcl file to load instead of downloading one: the
// library itself (libkcl.so, libkcl.dylib or kcl.dll), as extracted from
// its kcl-lib-<version>-<goos>-<goarch> archive. It must hash to the
// sha256 forge pins for this platform.
const EnvPath = "FORGE_LIBKCL"

// Source says where Provide found the library.
type Source string

const (
	// SourceEmbedded is the copy compiled into forge.
	SourceEmbedded Source = "embedded"
	// SourceEnv is the file $FORGE_LIBKCL names.
	SourceEnv Source = "env"
	// SourceInstalled is the copy the native loader installed earlier.
	SourceInstalled Source = "installed"
	// SourceCache is forge's tool cache (downloaded on first use).
	SourceCache Source = "cache"
)

var (
	mu sync.Mutex
	// provided is where the bytes Provide handed the loader came from, ""
	// until it has.
	provided Source
)

// Provide makes the native KCL runtime loadable, fetching it on first use
// when this forge does not embed it, and reports where it came from. Call it
// before the first native KCL call; it is free when the library is embedded,
// and a no-op once it has succeeded. An error names the fix.
func Provide(ctx context.Context) (Source, error) {
	mu.Lock()
	defer mu.Unlock()
	if provided != "" {
		return provided, nil
	}
	if len(lib.CliLib) > 0 {
		return SourceEmbedded, nil
	}
	data, src, err := defaultProvider().provide(ctx)
	if err != nil {
		return "", err
	}
	lib.CliLib = data
	provided = src
	return src, nil
}

// Release drops the bytes Provide handed the loader, once the loader has
// installed them: kcl-lang.io/lib reads lib.CliLib only while installing.
// It leaves an embedded copy alone.
func Release() {
	mu.Lock()
	defer mu.Unlock()
	if provided != "" {
		lib.CliLib = nil
	}
}

// provider is Provide's decision, with every input injectable.
type provider struct {
	goos, goarch string
	// version is the KCL version kcl-lang.io/lib was built for
	// (install.KCL_VERSION): what its kcl.version file records.
	version string
	tool    toolfetch.Tool
	getenv  func(string) string
	// nativeDir is where kcl-lang.io/lib installs the library, or an error
	// when it cannot be resolved.
	nativeDir func() (string, error)
	// fetch installs tool in forge's tool cache and returns the path.
	fetch func(ctx context.Context, t toolfetch.Tool) (string, error)
	// url is where fetch downloads from, for the error message.
	url func(t toolfetch.Tool) string
	// remove invalidates an unverified native installation's version marker.
	remove func(string) error
}

func defaultProvider() *provider {
	return &provider{
		goos: runtime.GOOS, goarch: runtime.GOARCH,
		version: install.KCL_VERSION, tool: toolfetch.LibKCL,
		getenv:    os.Getenv,
		nativeDir: NativeDir,
		fetch: func(ctx context.Context, t toolfetch.Tool) (string, error) {
			path, _, err := toolfetch.Ensure(ctx, t)
			return path, err
		},
		url:    func(t toolfetch.Tool) string { return toolfetch.New().URL(t) },
		remove: os.Remove,
	}
}

// NativeDir is where kcl-lang.io/lib/go/native installs and loads the
// library: $KCL_LIB_HOME, else <user cache dir>/kcl (its loader.go).
func NativeDir() (string, error) {
	if v := os.Getenv("KCL_LIB_HOME"); v != "" {
		return v, nil
	}
	home, err := lazypath.CacheHomeWithError()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "kcl"), nil
}

func (p *provider) platform() string { return p.goos + "/" + p.goarch }

func (p *provider) file() string { return p.tool.Binary(p.goos) }

// pin is the sha256 forge compiled in for this platform's library.
func (p *provider) pin() (string, bool) {
	sum, ok := p.tool.BinaryChecksums[p.tool.Asset(p.goos, p.goarch)]
	return sum, ok
}

func (p *provider) provide(ctx context.Context) ([]byte, Source, error) {
	if p.version != p.tool.Version {
		// A kcl-lang.io/lib bump that left toolfetch.LibKCL behind; the
		// tests catch it first, this keeps a release from loading a library
		// built for another runtime.
		return nil, "", fmt.Errorf("this forge was built with kcl-lang.io/lib %s but pins libkcl %s; "+
			"it cannot load KCL's native runtime.\n  fix: use a forge built from source (`go install github.com/reliant-labs/forge/cmd/forge@<version>`), which embeds it, and report this build",
			p.version, p.tool.Version)
	}
	want, ok := p.pin()
	if !ok {
		return nil, "", fmt.Errorf("this forge does not embed KCL's native runtime, and kcl-lang/kcl %s publishes none for %s that forge has a checksum for.\n"+
			"  fix: use a forge built from source on this platform (`go install github.com/reliant-labs/forge/cmd/forge@<version>`), which embeds it",
			p.tool.Version, p.platform())
	}

	// The loader may reuse its installed file instead of CliLib, even when
	// FORGE_LIBKCL supplies the bytes. Validate it before choosing any source.
	installed, available, err := p.installed(want)
	if err != nil {
		return nil, "", err
	}

	if path := strings.TrimSpace(p.getenv(EnvPath)); path != "" {
		data, err := p.readVerified(path, want)
		if err != nil {
			return nil, "", fmt.Errorf("%s=%s: %w\n  fix: point %s at the %s inside %s, or unset it to download that file",
				EnvPath, path, err, EnvPath, p.file(), p.url(p.tool))
		}
		return data, SourceEnv, nil
	}

	if available {
		return installed, SourceInstalled, nil
	}

	path, err := p.fetch(ctx, p.tool)
	if err != nil {
		return nil, "", fmt.Errorf("this forge does not embed KCL's native runtime (libkcl %s for %s), and installing it failed: %w\n"+
			"  fix: retry with network access (FORGE_TOOLS_MIRROR serves it from a mirror of github.com), "+
			"or install it ahead with `forge tools install libkcl`, "+
			"or download %s elsewhere, extract %s, and set %s to its path",
			p.tool.Version, p.platform(), err, p.url(p.tool), p.file(), EnvPath)
	}
	data, err := p.readVerified(path, want)
	if err != nil {
		return nil, "", fmt.Errorf("libkcl %s in forge's tool cache: %w", p.tool.Version, err)
	}
	return data, SourceCache, nil
}

// installed returns the library the native loader installed earlier, when
// its kcl.version is this KCL version's and its bytes match the pin. A
// library whose kcl.version claims this version but whose bytes do not
// match would be loaded as it is (the loader rewrites only on a version
// change), so its kcl.version is removed: the loader then installs the
// verified bytes over it. If invalidation fails, no source is safe to load.
func (p *provider) installed(want string) ([]byte, bool, error) {
	dir, err := p.nativeDir()
	if err != nil || dir == "" {
		return nil, false, nil
	}
	versionFile := filepath.Join(dir, "kcl.version")
	recorded, err := os.ReadFile(versionFile) // #nosec G304 -- the KCL runtime's own install directory
	if err != nil || string(recorded) != fmt.Sprintf("%s-%s-%s", p.version, p.goos, p.goarch) {
		return nil, false, nil
	}
	data, err := p.readVerified(filepath.Join(dir, p.file()), want)
	if err != nil {
		if removeErr := p.remove(versionFile); removeErr != nil && !os.IsNotExist(removeErr) {
			return nil, false, fmt.Errorf("libkcl native installation is unverified (%v); cannot invalidate %s: %w\n  fix: remove the version marker before retrying", err, versionFile, removeErr)
		}
		return nil, false, nil
	}
	return data, true, nil
}

// errMismatch is a library whose sha256 is not the pinned one.
var errMismatch = errors.New("sha256 mismatch")

// readVerified reads path and checks the bytes it read against want.
func (p *provider) readVerified(path, want string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a library path forge resolved or the user named
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(data)
	if got := hex.EncodeToString(h[:]); got != want {
		return nil, fmt.Errorf("%w: %s is %s, but forge pins %s for libkcl %s on %s",
			errMismatch, filepath.Base(path), got, want, p.tool.Version, p.platform())
	}
	return data, nil
}
