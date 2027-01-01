// Package kclmod reads the kcl.mod a render evaluates — its root, its
// [profile], and its [dependencies] resolved to local directories — without
// linking KCL's package manager (kpm) into forge.
//
// # Why not kpm
//
// forge rendered through kpm's client.Run through v1.14. kpm's Go API drags in
// every fetcher it supports (go-getter with the AWS and GCS SDKs, go-git,
// containers/image, the moby client, oras): about 45 MB of a stripped forge
// binary and ~600 packages, for a feature no forge-built project of ours uses
// (their kcl.mod files declare no [dependencies]; `forge` and [forge_projects]
// are external packages forge supplies itself — internal/kclvendor,
// internal/kclprojects).
//
// # How dependencies resolve now
//
// A `path` dependency (and the path dependencies of its own kcl.mod, as kpm
// walked them) is a directory on disk: forge resolves it here, relative to the
// kcl.mod that declares it, with no subprocess.
//
// Any other dependency — git, OCI, or a registry version — is resolved by the
// KCL CLI, the release forge pins and verifies (internal/toolfetch, the same
// binary `forge tools install kcl` installs), with `kcl mod metadata --update`
// in the module root. That is the same kpm code, at the same version, that
// forge used to link: the same KCL_PKG_PATH / XDG cache, the same kcl.mod.lock,
// the same registry settings (KPM_REG …). forge never re-implements a fetcher.
// The CLI is fetched only when such a dependency exists, so a dependency-free
// project — every project forge scaffolds — never needs it.
//
//forge:exclude-contract: kcl.mod reading and dependency resolution as free functions over local files (a non-path dependency goes to the pinned kcl CLI as a subprocess, not through a client this package holds); its one exported method is the Dep record's ExternalPkgArg spelling, and nothing substitutes it
package kclmod

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/reliant-labs/forge/internal/toolfetch"
)

// FileName is the KCL module manifest.
const FileName = "kcl.mod"

// FindRoot returns the absolute directory of the kcl.mod that owns path — a
// package directory or a .k file — or "" when there is none. It is kpm's
// root search: path itself when it is a directory holding a kcl.mod, else
// the nearest ancestor of path's directory that holds one.
func FindRoot(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if exists(filepath.Join(abs, FileName)) {
		return abs
	}
	for dir := filepath.Dir(abs); ; {
		if exists(filepath.Join(dir, FileName)) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Profile is a kcl.mod [profile]: compile options the module declares for
// itself. Every field is optional; nil means the module did not set it.
type Profile struct {
	Entries     *[]string `toml:"entries"`
	DisableNone *bool     `toml:"disable_none"`
	SortKeys    *bool     `toml:"sort_keys"`
	Selectors   *[]string `toml:"selectors"`
	Overrides   *[]string `toml:"overrides"`
	Options     *[]string `toml:"arguments"`
}

// Mod is the part of a kcl.mod a render reads.
type Mod struct {
	// Dir is the absolute directory holding the kcl.mod.
	Dir string
	// Profile is the [profile] table, nil when there is none.
	Profile *Profile
	// deps are the [dependencies] entries, sorted by name.
	deps []depSpec
}

// depSpec is one [dependencies] entry.
type depSpec struct {
	name string
	// path is the local directory of a path dependency, absolute. Empty for
	// every other kind.
	path string
}

func (d depSpec) local() bool { return d.path != "" }

// Load reads dir/kcl.mod.
func Load(dir string) (*Mod, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", dir, err)
	}
	modPath := filepath.Join(abs, FileName)
	data, err := os.ReadFile(modPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", modPath, err)
	}
	var raw struct {
		Profile      *Profile       `toml:"profile"`
		Dependencies map[string]any `toml:"dependencies"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", modPath, err)
	}
	m := &Mod{Dir: abs, Profile: raw.Profile}
	for name, v := range raw.Dependencies {
		m.deps = append(m.deps, depSpec{name: name, path: localPath(abs, v)})
	}
	sort.Slice(m.deps, func(i, j int) bool { return m.deps[i].name < m.deps[j].name })
	return m, nil
}

// localPath is the absolute directory of a path dependency — a table whose
// source is `path` alone — or "" for a git, OCI or registry one. A relative
// path is relative to the declaring kcl.mod, as kpm resolves it.
func localPath(modDir string, v any) string {
	t, ok := v.(map[string]any)
	if !ok {
		return "" // `name = "1.2.3"`: a registry version
	}
	p, ok := t["path"].(string)
	if !ok || p == "" {
		return ""
	}
	for _, remote := range []string{"git", "oci", "url"} {
		if _, ok := t[remote]; ok {
			return ""
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(modDir, filepath.FromSlash(p))
}

// Dep is one resolved dependency: the name KCL imports it by and the local
// directory that holds it.
type Dep struct {
	// Name is the import name: the kcl.mod key with every '-' made '_', as
	// kpm aliases it.
	Name string
	// Path is the absolute directory of the package.
	Path string
}

// ExternalPkgArg is the dependency in the `name=path` form KCL's external
// package option takes.
func (d Dep) ExternalPkgArg() string { return d.Name + "=" + d.Path }

func alias(name string) string { return strings.ReplaceAll(name, "-", "_") }

// ResolveDeps resolves the [dependencies] of the module at dir, transitively,
// to local directories, sorted by name. A dir with no kcl.mod has none.
//
// Path dependencies resolve here. When the graph holds anything else, the
// whole graph is resolved by the pinned KCL CLI instead (see the package doc),
// which downloads what it lacks; its progress goes to stderr.
func ResolveDeps(ctx context.Context, dir string, stderr io.Writer) ([]Dep, error) {
	if !exists(filepath.Join(dir, FileName)) {
		return nil, nil
	}
	root, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if len(root.deps) == 0 {
		return nil, nil
	}
	deps, remote, err := resolveLocal(root)
	if err != nil {
		return nil, err
	}
	if remote == "" {
		return deps, nil
	}
	return resolveWithCLI(ctx, root.Dir, remote, stderr)
}

// resolveLocal walks the path dependencies of root and theirs. remote names
// the first dependency it met that is not a path one (and so needs the CLI);
// "" means the whole graph is local and deps is the answer.
func resolveLocal(root *Mod) (deps []Dep, remote string, err error) {
	seen := map[string]bool{}
	// Breadth-first, so a name declared closer to the root wins: the root
	// module's own dependency before any dependency's, as kpm keeps the
	// direct one.
	for queue := []*Mod{root}; len(queue) > 0; queue = queue[1:] {
		m := queue[0]
		for _, d := range m.deps {
			if !d.local() {
				if remote == "" {
					remote = d.name
				}
				continue
			}
			name := alias(d.name)
			if seen[name] {
				continue
			}
			seen[name] = true
			info, err := os.Stat(d.path)
			if err != nil || !info.IsDir() {
				return nil, "", fmt.Errorf("%s: dependency %q: path %s is not a directory", filepath.Join(m.Dir, FileName), d.name, d.path)
			}
			deps = append(deps, Dep{Name: name, Path: d.path})
			if !exists(filepath.Join(d.path, FileName)) {
				continue
			}
			child, err := Load(d.path)
			if err != nil {
				return nil, "", err
			}
			queue = append(queue, child)
		}
	}
	sort.Slice(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })
	return deps, remote, nil
}

// ensureKCL returns the path of the pinned KCL CLI, installing it on first
// use. A var so tests can supply a fake CLI.
var ensureKCL = func(ctx context.Context) (string, error) {
	path, _, err := toolfetch.Ensure(ctx, toolfetch.KCL)
	if err == nil {
		return path, nil
	}
	// A platform the KCL release does not publish (or a machine with no
	// route to it) can still have a kcl of its own on PATH.
	if onPath, lerr := exec.LookPath("kcl"); lerr == nil {
		return onPath, nil
	}
	return "", err
}

// metadata is the document `kcl mod metadata` prints.
type metadata struct {
	Packages map[string]struct {
		Name         string `json:"name"`
		ManifestPath string `json:"manifest_path"`
	} `json:"packages"`
}

// resolveWithCLI resolves the module at dir with `kcl mod metadata --update`.
func resolveWithCLI(ctx context.Context, dir, remote string, stderr io.Writer) ([]Dep, error) {
	kclBin, err := ensureKCL(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s declares dependency %q, which is not a local path; forge resolves git, OCI and registry dependencies with the KCL CLI, which is not available: %w\n"+
			"  Fix: run `forge tools install kcl` (or put the kcl CLI on PATH), then retry",
			filepath.Join(dir, FileName), remote, err)
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	var stdout, errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, kclBin, "mod", "metadata", "--update")
	cmd.Dir = dir
	cmd.Stdout = &stdout
	cmd.Stderr = io.MultiWriter(stderr, &errBuf)
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("resolve the dependencies of %s with `kcl mod metadata --update`: %w\n%s", filepath.Join(dir, FileName), err, msg)
	}
	md, err := parseMetadata(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("resolve the dependencies of %s: %w", filepath.Join(dir, FileName), err)
	}
	deps := make([]Dep, 0, len(md.Packages))
	for key, p := range md.Packages {
		name := p.Name
		if name == "" {
			name = key
		}
		path := p.ManifestPath
		if path == "" {
			return nil, fmt.Errorf("resolve the dependencies of %s: `kcl mod metadata` gave package %q no path", filepath.Join(dir, FileName), name)
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		deps = append(deps, Dep{Name: alias(name), Path: filepath.Clean(path)})
	}
	sort.Slice(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })
	return deps, nil
}

// parseMetadata reads the metadata document from the CLI's stdout: the whole
// of it, or else the last line that is a JSON object, so a progress line some
// release prints ahead of the document cannot break the parse.
func parseMetadata(out []byte) (metadata, error) {
	trimmed := strings.TrimSpace(string(out))
	var whole metadata
	if json.Unmarshal([]byte(trimmed), &whole) == nil {
		return whole, nil
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var md metadata
		if err := json.Unmarshal([]byte(line), &md); err != nil {
			return metadata{}, fmt.Errorf("parse `kcl mod metadata` output: %w", err)
		}
		return md, nil
	}
	return metadata{}, errors.New("`kcl mod metadata` printed no metadata document")
}
