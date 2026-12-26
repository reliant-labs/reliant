package stackdetect

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/frontenddeps"
)

// Workspaces: a monorepo's packages live below the top level (apps/web,
// packages/api, crates/server), where the root-and-top-level scan cannot see
// them. The root's workspace declaration names them, and each is read as a
// unit of its own.

// Workspace kinds: the tool whose declaration names the members.
const (
	// package.json "workspaces", named by the package manager the root's
	// lockfile says installs it.
	WorkspaceNPM  = "npm"
	WorkspaceYarn = "yarn"
	WorkspaceBun  = "bun"
	// pnpm-workspace.yaml.
	WorkspacePNPM  = "pnpm"
	WorkspaceCargo = "cargo"
	WorkspaceGo    = "go"
	WorkspaceNx    = "nx" // project.json projects
	WorkspaceLerna = "lerna"
)

// Workspace says a unit is a member of a workspace declared at the root.
type Workspace struct {
	// Kind is npm, yarn, bun, pnpm, cargo, go, nx or lerna.
	Kind string `json:"kind"`
	// Root is the directory that declares it, relative to the scanned root.
	Root string `json:"root"`
	// Tools are the monorepo task runners the root configures (turborepo,
	// nx), which run each member's own scripts.
	Tools []string `json:"tools,omitempty"`
}

// hostedWorkspaceFrontends are the workspace kinds whose static frontend
// members the slow lane builds from the member's directory
// (internal/deploytarget TestStaticStacksBuildAndPublish, its monorepo
// fixture): forge's install there resolves the workspace.
var hostedWorkspaceFrontends = map[string]bool{WorkspaceNPM: true}

// workspaces is what the root declares: each member directory (slash path
// relative to the root) and the kind that names it.
type workspaces struct {
	members []string
	kind    map[string]string
	tools   []string
}

// readWorkspaces reads the root's workspace declarations. Globs are expanded
// against the tree (`*` one level, `**` up to three); a pattern starting with
// `!` excludes.
func readWorkspaces(root string) workspaces {
	ws := workspaces{kind: map[string]string{}}
	s := newScan(root, ".")
	add := func(kind string, patterns []string) {
		for _, dir := range expandMembers(root, patterns) {
			if _, seen := ws.kind[dir]; !seen {
				ws.kind[dir] = kind
				ws.members = append(ws.members, dir)
			}
		}
	}
	if pkg, ok := readPackageJSON(s); ok {
		kind := WorkspaceNPM
		switch frontenddeps.PackageManager(root, "npm") {
		case "yarn":
			kind = WorkspaceYarn
		case "bun":
			kind = WorkspaceBun
		}
		add(kind, npmWorkspacePatterns(pkg.Workspaces))
	}
	if raw := s.read("pnpm-workspace.yaml"); raw != "" {
		var doc struct {
			Packages []string `yaml:"packages"`
		}
		if yaml.Unmarshal([]byte(raw), &doc) == nil {
			add(WorkspacePNPM, doc.Packages)
		}
	}
	if raw := s.read("lerna.json"); raw != "" {
		var doc struct {
			Packages []string `json:"packages"`
		}
		if json.Unmarshal([]byte(raw), &doc) == nil {
			add(WorkspaceLerna, doc.Packages)
		}
	}
	if raw := s.read("Cargo.toml"); raw != "" {
		var doc struct {
			Workspace struct {
				Members []string `toml:"members"`
				Exclude []string `toml:"exclude"`
			} `toml:"workspace"`
		}
		if _, err := toml.Decode(raw, &doc); err == nil {
			pats := doc.Workspace.Members
			for _, e := range doc.Workspace.Exclude {
				pats = append(pats, "!"+e)
			}
			add(WorkspaceCargo, pats)
		}
	}
	if raw := s.read("go.work"); raw != "" {
		add(WorkspaceGo, goWorkUses(raw))
	}
	if s.file("nx.json") {
		ws.tools = append(ws.tools, "nx")
		add(WorkspaceNx, nxProjects(root))
	}
	if s.file("turbo.json") {
		ws.tools = append(ws.tools, "turborepo")
	}
	sort.Strings(ws.members)
	return ws
}

// npmWorkspacePatterns reads package.json "workspaces": an array, or yarn's
// {"packages": [...]}.
func npmWorkspacePatterns(raw json.RawMessage) []string {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Packages
	}
	return nil
}

var goWorkUseRE = regexp.MustCompile(`(?m)^\s*use\s+(?:\(\s*([^)]*)\)|(\S+))`)

// goWorkUses are a go.work file's `use` directories.
func goWorkUses(raw string) []string {
	var out []string
	for _, m := range goWorkUseRE.FindAllStringSubmatch(raw, -1) {
		block := m[2]
		if m[1] != "" {
			block = m[1]
		}
		for _, line := range strings.Split(block, "\n") {
			if f := strings.Fields(strings.SplitN(line, "//", 2)[0]); len(f) > 0 {
				out = append(out, strings.Trim(f[0], `"`))
			}
		}
	}
	return out
}

// nxProjects are the directories holding an Nx project.json, two levels
// down at most (apps/web, libs/ui).
func nxProjects(root string) []string {
	var out []string
	for _, pat := range []string{"*/project.json", "*/*/project.json"} {
		matches, _ := filepath.Glob(filepath.Join(root, pat))
		for _, m := range matches {
			rel, err := filepath.Rel(root, filepath.Dir(m))
			if err == nil && rel != "." {
				out = append(out, filepath.ToSlash(rel))
			}
		}
	}
	return out
}

// expandMembers resolves workspace patterns to member directories (slash
// paths relative to root, never the root itself, never a skipped or hidden
// directory).
func expandMembers(root string, patterns []string) []string {
	include := map[string]bool{}
	var excludes []string
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, "!") {
			excludes = append(excludes, path.Clean(strings.TrimPrefix(strings.TrimPrefix(p, "!"), "./")))
			continue
		}
		for _, dir := range globDirs(root, path.Clean(strings.TrimPrefix(p, "./"))) {
			include[dir] = true
		}
	}
	var out []string
	for dir := range include {
		excluded := false
		for _, ex := range excludes {
			if ok, _ := path.Match(ex, dir); ok || ex == dir {
				excluded = true
			}
		}
		if !excluded {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// globDirs is the directories pattern matches under root. `**` matches up
// to three levels.
func globDirs(root, pattern string) []string {
	if pattern == "" || pattern == "." || strings.HasPrefix(pattern, "..") {
		return nil
	}
	pats := []string{pattern}
	if strings.Contains(pattern, "**") {
		pats = nil
		for _, rep := range []string{"*", "*/*", "*/*/*"} {
			pats = append(pats, strings.Replace(pattern, "**", rep, 1))
		}
	}
	var out []string
	for _, p := range pats {
		matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(p)))
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || !fi.IsDir() {
				continue
			}
			rel, err := filepath.Rel(root, m)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			if workspaceSkipped(rel) {
				continue
			}
			out = append(out, rel)
		}
	}
	return out
}

// workspaceSkipped reports a member path inside a directory that is never a
// unit (node_modules, build output, a hidden directory).
func workspaceSkipped(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if SkipDir(part) {
			return true
		}
	}
	return false
}

// workspaceLibrary says why a workspace member is a library rather than
// something that ships ("" when it ships): a package with no app framework
// and nothing to start, a Go module with no main package, a crate with no
// binary.
func workspaceLibrary(u Unit) string {
	switch {
	case u.Stack.ID == "node" && u.Stack.Framework == "Node.js" && u.Runtime.StartSource != StartPackageScript:
		return "a package with no app framework and no start script"
	case u.Stack.ID == "go" && u.Build.Kind != BuildTemplate:
		return "a Go module with no main package"
	case u.Stack.ID == "rust" && u.Build.Kind != BuildTemplate:
		return "a crate with no binary"
	}
	return ""
}

// markWorkspaceMember records the workspace a unit belongs to and what that
// changes about hosting it zero-config. forge builds a member from its own
// directory: its maintained Dockerfile's context is the member alone, so the
// workspace's other packages are missing from the image, and a frontend's
// install runs in the member's directory.
func markWorkspaceMember(u *Unit, ws Workspace) {
	u.Workspace = &ws
	switch {
	case u.Build.Kind == BuildTemplate:
		u.Runtime.Hosted = false
		u.Runtime.Note = "a member of the " + ws.Kind + " workspace at the root: forge's maintained Dockerfile builds " + u.Dir +
			"/ alone, without the workspace's other packages, so it is not claimed as hosted. Write a Dockerfile whose context is the repository root (`forge project detect " +
			u.Dir + " --write-dockerfile` is a starting point) and declare it"
	case u.Build.Kind == BuildFrontend && u.Runtime.Hosted && !hostedWorkspaceFrontends[ws.Kind]:
		u.Runtime.Hosted = false
		u.Runtime.Note = "a member of the " + ws.Kind + " workspace at the root: forge builds it from " + u.Dir +
			"/, and no test proves that install resolves this kind of workspace yet: declare it (path = \"" + u.Dir + "\"), run `forge env build <env> --plan`, then a staging deploy"
	}
}

// HostedWorkspaceFrontends lists the workspace kinds whose static members
// the slow lane proves, sorted.
func HostedWorkspaceFrontends() []string {
	out := make([]string, 0, len(hostedWorkspaceFrontends))
	for k := range hostedWorkspaceFrontends {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
