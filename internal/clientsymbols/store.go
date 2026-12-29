// Package clientsymbols keeps a mobile app's debug files on this machine:
// the store a self-hosted env's issues are symbolicated from.
//
//	.forge/client-symbols/<env>/<app>/<build>/   one build (pkg/symbolicate's layout)
//
// A hosted env's debug files live in the platform registry instead
// (internal/deploytarget/client_symbols_oci.go), where the control plane
// reads them; this store is what `forge obs issues` reads for a local backend.
//
// Retention: every uploaded build is kept until it is replaced by an upload
// of the same build or removed by hand. An app's old builds crash for months
// after a newer one ships (users update late), so age is no reason to drop
// one; the directory is .forge's, which is never committed.
package clientsymbols

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/reliant-labs/forge/pkg/symbolicate"
)

// DirName is the store's directory under the project's .forge.
const DirName = "client-symbols"

var (
	// appRE is forge.ClientApp.name's pattern (kcl/schema.k).
	appRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	// buildRE is a build a directory may be named after: what an app reports
	// as app.build or service.version (412, 1.4.0+412, 2026.12.15-rc1).
	buildRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
)

// ValidBuild reports whether build can be filed.
func ValidBuild(build string) bool {
	return buildRE.MatchString(build) && build != "." && build != ".."
}

// ValidApp reports whether app is a forge.ClientApp name.
func ValidApp(app string) bool { return appRE.MatchString(app) }

// Store is one env's debug files.
type Store struct {
	// Root is .forge/client-symbols/<env>.
	Root string
}

// ForEnv is the store of env in the project at projectDir.
func ForEnv(projectDir, env string) Store {
	if projectDir == "" {
		projectDir = "."
	}
	return Store{Root: filepath.Join(projectDir, ".forge", DirName, env)}
}

// BuildInfo is one filed build.
type BuildInfo struct {
	App      string               `json:"app"`
	Build    string               `json:"build"`
	Dir      string               `json:"dir"`
	FiledAt  time.Time            `json:"filed_at"`
	Manifest symbolicate.Manifest `json:"manifest"`
}

// Put files a build: the inputs are assembled into a fresh directory beside
// the build's, which then replaces it, so a reader never sees a half-filed
// build and a re-upload of a build drops files the new one does not hold.
func (s Store) Put(app, build string, inputs []string, opts symbolicate.AssembleOptions) (BuildInfo, error) {
	if !ValidApp(app) {
		return BuildInfo{}, fmt.Errorf("app %q is not a forge.ClientApp name (lowercase letters, digits, '_', '.' and '-')", app)
	}
	if !ValidBuild(build) {
		return BuildInfo{}, fmt.Errorf("build %q must be letters, digits, '.', '_', '+' and '-' (what the app reports as app.build)", build)
	}
	appDir := filepath.Join(s.Root, app)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return BuildInfo{}, err
	}
	staging, err := os.MkdirTemp(appDir, ".upload-")
	if err != nil {
		return BuildInfo{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	tmp := filepath.Join(staging, "build")
	m, err := symbolicate.Assemble(tmp, app, build, inputs, opts)
	if err != nil {
		return BuildInfo{}, err
	}
	dst := filepath.Join(appDir, build)
	old := filepath.Join(staging, "old")
	if err := os.Rename(dst, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return BuildInfo{}, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return BuildInfo{}, err
	}
	return BuildInfo{App: app, Build: build, Dir: dst, FiledAt: time.Now().UTC(), Manifest: m}, nil
}

// Open reads a filed build; ok is false when none is filed.
func (s Store) Open(app, build string) (*symbolicate.Build, bool, error) {
	if !ValidApp(app) || !ValidBuild(build) {
		return nil, false, nil
	}
	dir := filepath.Join(s.Root, app, build)
	if _, err := os.Stat(filepath.Join(dir, symbolicate.ManifestName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	b, err := symbolicate.OpenBuild(os.DirFS(dir))
	if err != nil {
		return nil, false, fmt.Errorf("debug files of %s build %s (%s): %w", app, build, dir, err)
	}
	return b, true, nil
}

// Apps are the apps with at least one filed build.
func (s Store) Apps() []string {
	entries, err := os.ReadDir(s.Root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && ValidApp(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Builds lists an app's filed builds, newest filed first.
func (s Store) Builds(app string) ([]BuildInfo, error) {
	if !ValidApp(app) {
		return nil, nil
	}
	appDir := filepath.Join(s.Root, app)
	entries, err := os.ReadDir(appDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []BuildInfo
	for _, e := range entries {
		if !e.IsDir() || !ValidBuild(e.Name()) {
			continue
		}
		b, ok, err := s.Open(app, e.Name())
		if err != nil || !ok {
			continue
		}
		info := BuildInfo{App: app, Build: e.Name(), Dir: filepath.Join(appDir, e.Name()), Manifest: b.Manifest}
		if st, err := os.Stat(filepath.Join(info.Dir, symbolicate.ManifestName)); err == nil {
			info.FiledAt = st.ModTime().UTC()
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FiledAt.After(out[j].FiledAt) })
	return out, nil
}
