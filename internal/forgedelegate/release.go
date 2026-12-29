package forgedelegate

// The pin's release binary: what Pinned installs before it would build the pin.
//
// A forge release publishes forge_<goos>_<goarch>.tar.gz (about 60 MB) for six
// platforms. Building the same forge with `go install` downloads about 1.5 GB
// of modules into GOMODCACHE and links for a minute or more, so the hand-off
// takes the release binary whenever one serves the pin, and builds only when
// none does (Release.Fetch's ErrNoRelease).
//
// VERIFICATION is the one @reliantlabs/forge's npm launcher (npm/lib/install.js)
// and the scaffolded scripts/forge.sh use. The archive must match the
// checksums pinned in the npm package of the same version
// (lib/release-checksums.txt): forge's release workflow writes them only after
// the release's Sigstore signature verified, and npm's provenance covers the
// package. The release's own checksums.txt cannot detect a tampered release
// (whoever can replace one asset can replace both), so it is used only when
// that package cannot be had, with a warning; FORGE_REQUIRE_SIGNATURE=1
// refuses that instead. A mismatch is always an error, and never falls back
// to a build: a build would hide the tampering the check just found.
//
// The cache entry is Pinned's, <cache>/<pin>/<goos>-<goarch>/forge, so a
// binary scripts/forge.sh downloaded serves the hand-off, and the reverse.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/toolfetch"
)

// The environment Release reads, the same names scripts/forge.sh and the npm
// launcher read.
const (
	// ReleaseBaseURLEnv replaces https://github.com/reliant-labs/forge/releases
	// with a mirror serving the same <base>/download/<tag>/<asset> paths.
	ReleaseBaseURLEnv = "FORGE_RELEASE_BASE_URL"
	// NPMRegistryEnv replaces https://registry.npmjs.org, where the signed
	// checksums are read from.
	NPMRegistryEnv = "FORGE_NPM_REGISTRY"
	// RequireSignatureEnv, set to 1, refuses a release whose signed checksums
	// cannot be had, instead of checking it against the release's own
	// checksums.txt.
	RequireSignatureEnv = "FORGE_REQUIRE_SIGNATURE"
)

const (
	defaultReleaseBaseURL = "https://github.com/reliant-labs/forge/releases"
	defaultNPMRegistry    = "https://registry.npmjs.org"
	// npmPackage is the npm package whose lib/release-checksums.txt pins each
	// release's archive digests.
	npmPackage = "@reliantlabs/forge"
	// checksumsMember is that file's name in the package.
	checksumsMember = "release-checksums.txt"
	// maxChecksumsBytes bounds a checksums file: six lines of 90 bytes.
	maxChecksumsBytes = 1 << 20
)

// ErrNoRelease means no release binary serves the pin: it is not a release
// version, this platform has none, or it could not be downloaded. Pinned
// builds the pin instead, saying why.
var ErrNoRelease = errors.New("no forge release binary serves this pin")

// ErrChecksum means the downloaded archive is not the one its checksums
// name. Nothing was installed, and nothing is built in its place.
var ErrChecksum = toolfetch.ErrChecksum

// noRelease is an ErrNoRelease whose message is the reason alone.
type noRelease struct{ why string }

func (e *noRelease) Error() string { return e.why }
func (e *noRelease) Is(target error) bool {
	return target == ErrNoRelease
}

func noReleasef(format string, args ...any) error {
	return &noRelease{why: fmt.Sprintf(format, args...)}
}

// releasePlatforms are the platforms a forge release publishes an archive
// for (scripts/build-release-assets.sh).
var releasePlatforms = map[string]bool{
	"linux/amd64": true, "linux/arm64": true,
	"darwin/amd64": true, "darwin/arm64": true,
	"windows/amd64": true, "windows/arm64": true,
}

// Release downloads and verifies forge's release binaries. NewRelease returns
// the one Pinned uses; tests point its URLs at an httptest server.
type Release struct {
	// BaseURL is the releases page the archives are under, without
	// /download: $FORGE_RELEASE_BASE_URL, else forge's GitHub releases.
	BaseURL string
	// Registry is the npm registry the signed checksums come from:
	// $FORGE_NPM_REGISTRY, else registry.npmjs.org.
	Registry string
	// RequireSignature refuses a release whose signed checksums cannot be had.
	RequireSignature bool
	// Client downloads. Its redirects may not leave https (checkTransport).
	Client *http.Client
	// GOOS and GOARCH are the platform to install for.
	GOOS, GOARCH string
	// Log receives the download notice and the unsigned-checksums warning.
	Log io.Writer
}

// NewRelease returns the Release the hand-off uses, configured from the
// environment. It fails only on a FORGE_REQUIRE_SIGNATURE it cannot read.
func NewRelease(log io.Writer) (*Release, error) {
	require, err := requireSignature(os.Getenv(RequireSignatureEnv))
	if err != nil {
		return nil, err
	}
	base := strings.TrimSpace(os.Getenv(ReleaseBaseURLEnv))
	if base == "" {
		base = defaultReleaseBaseURL
	}
	registry := strings.TrimSpace(os.Getenv(NPMRegistryEnv))
	if registry == "" {
		registry = defaultNPMRegistry
	}
	return &Release{
		BaseURL:          base,
		Registry:         registry,
		RequireSignature: require,
		Client:           &http.Client{Timeout: 10 * time.Minute, CheckRedirect: checkRedirect},
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		Log:              log,
	}, nil
}

func requireSignature(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true, nil
	case "", "0", "false", "no":
		return false, nil
	}
	return false, fmt.Errorf("%s must be 1 or 0 (got: %s)", RequireSignatureEnv, v)
}

// checkTransport allows https, and plain http only to this machine (a local
// mirror, or a test's server), as the npm launcher does.
func checkTransport(u *url.URL) error {
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("refusing to download %s://%s%s: only https is allowed", u.Scheme, u.Host, u.Path)
}

// checkRedirect keeps every redirect hop to checkTransport's rule, so a
// redirect cannot downgrade a download to plain http.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return checkTransport(req.URL)
}

// unreleased says why pin names no release (a version a release tag could
// not be), or "" when it could.
func unreleased(pin string) string {
	switch {
	case !semver.IsValid(pin) || semver.Build(pin) != "" || semver.Canonical(pin) != pin:
		return pin + " is not a release version"
	case module.IsPseudoVersion(pin):
		return pin + " is a pseudo-version, which names a commit, not a release"
	}
	return ""
}

// Asset is the release archive name for the Release's platform.
func (r *Release) Asset() string { return "forge_" + r.GOOS + "_" + r.GOARCH + ".tar.gz" }

func (r *Release) logw() io.Writer {
	if r.Log != nil {
		return r.Log
	}
	return io.Discard
}

// Fetch installs pin's release binary as dir/forge (forge.exe on Windows),
// verified as the file comment describes; dir is a private staging directory
// the caller publishes from. An error wrapping ErrNoRelease means no release
// serves the pin, and says why; any other error (a checksum mismatch, an
// archive without forge, a canceled ctx) is final.
func (r *Release) Fetch(ctx context.Context, pin, dir string) error {
	if why := unreleased(pin); why != "" {
		return noReleasef("%s", why)
	}
	if platform := r.GOOS + "/" + r.GOARCH; !releasePlatforms[platform] {
		return noReleasef("forge releases ship no binary for %s", platform)
	}
	base, err := r.parsed(r.BaseURL)
	if err != nil {
		return err
	}
	registry, err := r.parsed(r.Registry)
	if err != nil {
		return err
	}
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: checkRedirect}
	}

	asset := r.Asset()
	download := base + "/download/" + pin
	fmt.Fprintf(r.logw(), "forge: downloading forge %s (%s, one time)\n", pin, asset)
	archive := filepath.Join(dir, asset)
	started := time.Now()
	got, err := toolfetch.Download(ctx, client, download+"/"+asset, archive)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return noReleasef("could not download %s/%s: %v", download, asset, err)
	}
	if fi, serr := os.Stat(archive); serr == nil {
		fmt.Fprintf(r.logw(), "forge: downloaded forge %s: %s\n", pin, toolfetch.Throughput(fi.Size(), time.Since(started)))
	}

	want, source, err := r.digest(ctx, client, pin, registry, download, asset, dir)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w for %s (%s expect %s, the download is %s); nothing was installed.\n"+
			"The release asset differs from the one its checksums name: it may have been tampered with. Report it: https://github.com/reliant-labs/forge/security",
			ErrChecksum, asset, source, want, got)
	}
	if err := toolfetch.ExtractExecutable(archive, asset, exeNameFor(r.GOOS), filepath.Join(dir, exeNameFor(r.GOOS)), 0o755); err != nil {
		return fmt.Errorf("unpack %s: %w", asset, err)
	}
	return os.Remove(archive)
}

// parsed is a base URL with no trailing slash, refused unless https (or http
// to this machine).
func (r *Release) parsed(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not a URL to download forge from", raw)
	}
	if err := checkTransport(u); err != nil {
		return "", err
	}
	return raw, nil
}

// digest returns the sha256 asset must have, and where it came from: the
// checksums signed for pin (its npm package), else the release's own
// checksums.txt with a warning, unless RequireSignature.
func (r *Release) digest(ctx context.Context, client *http.Client, pin, registry, download, asset, dir string) (sum, source string, err error) {
	version := strings.TrimPrefix(pin, "v")
	signed := fmt.Sprintf("the checksums signed for %s (npm %s@%s)", pin, npmPackage, version)
	tgzName := "forge-" + version + ".tgz"
	tgz := filepath.Join(dir, tgzName)
	data, npmErr := func() ([]byte, error) {
		if _, err := toolfetch.Download(ctx, client, registry+"/"+npmPackage+"/-/"+tgzName, tgz); err != nil {
			return nil, err
		}
		return toolfetch.ReadMember(tgz, tgzName, checksumsMember, maxChecksumsBytes)
	}()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if npmErr == nil {
		source = signed
	} else {
		if r.RequireSignature {
			return "", "", fmt.Errorf("%s could not be had (%v), and %s=1 refuses an unverified forge; nothing was installed", signed, npmErr, RequireSignatureEnv)
		}
		source = download + "/checksums.txt"
		file := filepath.Join(dir, "checksums.txt")
		if _, err := toolfetch.Download(ctx, client, source, file); err != nil {
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			return "", "", noReleasef("neither %s nor %s could be downloaded to verify it (%v; %v)", signed, source, npmErr, err)
		}
		if data, err = os.ReadFile(file); err != nil { // #nosec G304 -- the staging directory's own file
			return "", "", err
		}
		fmt.Fprintf(r.logw(), "forge: warning: %s could not be had (%v); checking %s against the release's own checksums.txt, which cannot detect a tampered release. %s=1 refuses instead.\n",
			signed, npmErr, asset, RequireSignatureEnv)
	}
	sum = digestIn(string(data), asset)
	if sum == "" {
		return "", "", fmt.Errorf("%s has no entry for %s", source, asset)
	}
	return sum, source, nil
}

// checksumLine is one line of a sha256sum-format checksums file.
var checksumLine = regexp.MustCompile(`^([0-9a-fA-F]{64})\s+\*?(\S+)\s*$`)

// digestIn returns asset's sha256 from a checksums file, lower-cased, or "".
func digestIn(checksums, asset string) string {
	sc := bufio.NewScanner(strings.NewReader(checksums))
	for sc.Scan() {
		if m := checksumLine.FindStringSubmatch(sc.Text()); len(m) == 3 && m[2] == asset {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

// exeNameFor is forge's executable name on goos.
func exeNameFor(goos string) string {
	if goos == "windows" {
		return "forge.exe"
	}
	return "forge"
}
