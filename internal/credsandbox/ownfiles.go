// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// `files: own`: a command that sees its own files and not the rest of the
// user's. The home, the cache directories, the projects directory and /srv
// start empty (View.Roots), and only what View.Keep names is put back:
//
//   - its own: the checkout it starts in with that checkout's git directory,
//     what its writable_checkouts name, and the agent's own scratch directory;
//   - what its workflow declared: `readable`, read-only;
//   - tools: the package managers' download caches, forge's tools, the
//     directories on PATH and the heavy-slot locks.
//
// Nothing a command can choose has a say in it, because a command's words are
// a model's, or a pull request's. The tools come from the daemon's
// environment, never from the command's. A path is taken only when no link
// leads to it inside the Roots, where an earlier step can have made one; the
// helper opens it the same way, so one made meanwhile is not followed either.
// A git directory is taken only when it names the checkout in turn: the
// checkout's own files can be rewritten to name any other.
//
// Everything else a plan does still applies, so what Hide names stays absent
// inside a directory that is put back.

// OwnFiles asks for `files: own`.
type OwnFiles struct {
	// Readable are the paths the workflow declared the command reads besides
	// its own. Relative ones are relative to the command's directory.
	Readable []string
	// Scratch is the agent's own scratch directory (AgentScratch), "" for a
	// command that is no agent's.
	Scratch string
}

// View is what a command with `files: own` sees of the user's files. Every
// path is a real one.
type View struct {
	// Roots start empty. What the command writes there outside Keep is its
	// own, and gone when it exits.
	Roots []string
	// Keep is put back, the shallowest first.
	Keep []Kept
	// ReadOnly protects declared readable paths outside Roots in place. They
	// must not be restored over paths the rest of the plan hides.
	ReadOnly []string `json:",omitempty"`
	// Cover are directories inside a kept one that stay empty, but for what
	// Keep names in them: a checkout of another repository inside the command's.
	Cover []string `json:",omitempty"`
	// Dir is the command's directory. It exists even when it is not kept.
	Dir string
	// Caches are where a step hands files over: the command is told what it
	// wrote there and lost.
	Caches []string `json:",omitempty"`
	// GitConfig is the .gitconfig in the command's empty home: who commits,
	// and nothing else of the user's.
	GitConfig, GitConfigPath string `json:",omitempty"`
	// Foreign is a git directory the checkout names that does not name the
	// checkout. The command runs without it, and is told.
	Foreign string `json:",omitempty"`

	// unsearched is why the command does not run: its directory may hold
	// another repository's checkout that was not found.
	unsearched error
}

// Kept is one path a View puts back.
type Kept struct {
	Path     string
	ReadOnly bool `json:",omitempty"`
	// Own is the command's to write, made when it is missing.
	Own bool `json:",omitempty"`
}

// managedCacheDir is a Reliant cloud machine's cache disk, and servicesDir
// where a machine keeps what it serves. Variables for the tests.
var (
	managedCacheDir = "/var/cache/workspace"
	servicesDir     = "/srv"
)

// AgentScratch is the directory in the chat's scratch that is one agent's own,
// "" when a name does not say which.
func AgentScratch(chatID, threadID string) string {
	home, _ := os.UserHomeDir()
	return agentScratch(home, chatID, threadID)
}

func agentScratch(home, chatID, threadID string) string {
	for _, id := range []string{chatID, threadID} {
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
			return ""
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(canonicalDir(home), ".reliant", "scratch", chatID, threadID)
}

// viewRoots are the directories that start empty: env is the daemon's own
// environment, which says where this user's caches and data are. links are the
// ones on the way to them, which the machine's owner made.
func viewRoots(home, projectsDir string, env []string) (roots, caches []string, links map[string]bool) {
	links = map[string]bool{}
	real := func(p string) string {
		on, p := resolveLinks(p)
		for _, l := range on {
			links[l] = true
		}
		return p
	}
	paths := append(goCaches(home, env), home, projectsDir, managedCacheDir, servicesDir,
		envValue(env, "XDG_CACHE_HOME"), envValue(env, "XDG_DATA_HOME"), envValue(env, "XDG_CONFIG_HOME"), envValue(env, "XDG_STATE_HOME"))
	for _, p := range cleanAbs(paths) {
		roots = append(roots, real(p))
	}
	for _, o := range cacheRootOverlays(home, env) {
		caches = append(caches, real(o.Path))
	}
	return outermost(cleanAbs(roots)), cleanAbs(caches), links
}

// outermost is paths, sorted, without those inside another.
func outermost(paths []string) []string {
	var out []string
	sort.Slice(paths, func(i, j int) bool { return depthOf(paths[i]) < depthOf(paths[j]) })
	for _, p := range paths {
		if !under(p, out...) {
			out = append(out, p)
		}
	}
	return out
}

// goCaches are the caches that hold source, or what was compiled from it: a
// module or a package of any repository that was ever built here.
func goCaches(home string, env []string) []string {
	var out []string
	for _, o := range cacheOverlays(home, env) {
		if strings.HasPrefix(o.Env, "GO") {
			out = append(out, o.Path)
		}
	}
	return append(out, envValue(env, "FORGE_GO_TRUSTED_CACHE"), defaultTrustedGoCache)
}

// viewTools are the shared tools and downloads a command keeps. Each is
// written privately, as without `files: own`.
func viewTools(home string, env []string) []Overlay {
	optional := func(p string) Overlay { return Overlay{Path: p, Cache: true, Optional: true} }
	var found []Overlay
	npm := envValue(env, "npm_config_cache")
	if npm == "" && home != "" {
		npm = filepath.Join(home, ".npm")
	}
	if npm != "" {
		// Not the whole directory: beside the downloads npm keeps the log of
		// every command it ran.
		found = append(found, optional(filepath.Join(npm, "_cacache")))
	}
	for _, s := range pnpmStores(home, env) {
		found = append(found, optional(s))
	}
	cache := envValue(env, "XDG_CACHE_HOME")
	if cache == "" && home != "" {
		cache = filepath.Join(home, ".cache")
	}
	if cache != "" {
		found = append(found, optional(filepath.Join(cache, "reliant", "forge-pinned")),
			optional(filepath.Join(cache, "forge", "tools")), optional(filepath.Join(cache, "forge", "pinned")))
	}
	found = append(found, optional(envValue(env, "FORGE_TOOLS_CACHE")), optional(managedToolsDir))
	found = append(found, pathOverlays(env, home)...)

	var source []string
	for _, p := range cleanAbs(goCaches(home, env)) {
		_, p = resolveLinks(p)
		source = append(source, p)
	}
	var out []Overlay
	for _, o := range found {
		if !filepath.IsAbs(o.Path) {
			continue
		}
		_, o.Path = resolveLinks(o.Path)
		// A Go cache on PATH is still a Go cache.
		if !under(o.Path, source...) && !holdsAny(o.Path, source) {
			out = append(out, o)
		}
	}
	return dedupeOverlays(out)
}

// toolchainVars name where a toolchain is installed, for the programs on PATH
// that only start it.
var toolchainVars = []string{"NVM_DIR", "PYENV_ROOT", "RUSTUP_HOME", "GOROOT", "JAVA_HOME"}

// ownView is the View of a command with `files: own`, and the paths its
// workflow named that it does not get: one that a link leads to, and one that
// holds a whole Root. declared are its accepted writable_checkouts, by their
// real paths.
func ownView(in planEnv, declared []string) (v *View, tools []Overlay, refused []string) {
	roots, caches, known := viewRoots(in.home, in.projectsDir, in.daemonEnv)
	v = &View{Roots: roots, Caches: caches, Dir: canonicalDir(in.cwd)}
	add := func(k Kept) {
		if k.Path != "" && under(k.Path, roots...) && !holdsAny(k.Path, roots) {
			v.Keep = append(v.Keep, k)
		}
	}
	group := ""
	if in.home != "" {
		group = canonicalDir(filepath.Join(in.home, ".reliant", "group-workspaces"))
	}
	// linked reports whether a link an earlier step can have made leads to
	// path. The links of a group chat's folder are Reliant's.
	linked := func(path string) bool {
		links, _ := followLinks(path)
		for _, l := range links {
			if under(l, roots...) && !known[l] && filepath.Dir(filepath.Dir(l)) != group {
				return true
			}
		}
		return false
	}

	// Its own.
	checkout := checkoutRoot(v.Dir)
	if holdsAny(checkout, roots) {
		checkout = "" // a home that is a dotfiles repository
	}
	own := append([]string(nil), declared...)
	switch {
	case linked(in.cwd):
		refused = append(refused, in.cwd)
	case checkout != "":
		own = append(own, checkout)
	case filepath.Dir(v.Dir) == group:
		add(Kept{Path: v.Dir, ReadOnly: true}) // the links; a project's checkout is a directory to start in
	case under(v.Dir, roots...) && !holdsAny(v.Dir, roots) && len(discoverCheckouts(v.Dir)) == 0:
		// A run's directory; one that holds checkouts stays empty.
		nested, err := nestedCheckouts(v.Dir)
		if v.unsearched = err; len(nested) == 0 {
			own = append(own, v.Dir)
		}
	}
	for _, w := range in.optIn {
		if linked(w) {
			refused = append(refused, w)
		}
	}
	if in.files.Scratch != "" {
		own = append(own, in.files.Scratch)
	}
	for _, o := range own {
		add(Kept{Path: o, Own: true})
		common, isLinked := commonDir(o)
		switch {
		case isLinked && !namesCheckout(o):
			v.Foreign = common
		case isLinked:
			add(Kept{Path: common})
		}
	}
	if checkout != "" {
		git, _ := commonDir(checkout)
		nested, err := nestedCheckouts(checkout)
		v.unsearched = err
		for _, c := range nested {
			// A submodule's repository is inside the checkout's own.
			if its, _ := commonDir(c); !under(c, declared...) && !under(its, git) {
				v.Cover = append(v.Cover, c)
			}
		}
	}

	// What its workflow declared.
	for _, r := range in.files.Readable {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if !filepath.IsAbs(r) {
			r = filepath.Join(in.cwd, r)
		}
		real := canonicalDir(r)
		switch {
		case linked(r) || real == "/" || holdsAny(real, roots):
			refused = append(refused, r)
		case !under(real, own...) || under(real, v.Cover...):
			if under(real, roots...) {
				add(Kept{Path: real, ReadOnly: true})
			} else {
				v.ReadOnly = append(v.ReadOnly, real)
			}
		}
	}

	// Tools, and the locks every command on the machine queues on.
	for _, o := range viewTools(in.home, in.daemonEnv) {
		if under(o.Path, roots...) && !under(o.Path, own...) {
			tools = append(tools, o)
			add(Kept{Path: o.Path})
		}
	}
	for _, name := range toolchainVars {
		if p := envValue(in.daemonEnv, name); filepath.IsAbs(p) {
			_, p = resolveLinks(p)
			add(Kept{Path: p, ReadOnly: true})
		}
	}
	if slots := slotDir(in.daemonEnv); slots != "" {
		_, slots = resolveLinks(slots)
		add(Kept{Path: slots})
	}
	// The heavy-slot wrapper is this program, and forge reads the policy.
	for _, p := range []string{in.executable, envValue(in.daemonEnv, "FORGE_STORAGE_POLICY")} {
		if filepath.IsAbs(p) {
			_, p = resolveLinks(p)
			add(Kept{Path: p, ReadOnly: true})
		}
	}
	v.Keep = dedupeKept(v.Keep)
	if in.home != "" {
		v.GitConfigPath, v.GitConfig = filepath.Join(canonicalDir(in.home), ".gitconfig"), gitIdentity(in.home)
	}
	return v, tools, refused
}

// restrictToOwn makes p the plan of a command with `files: own`: its View, and
// of the rest what is left to protect there. A path in an empty root needs no
// protection: what a command makes there is gone when it exits.
func restrictToOwn(p Plan, in planEnv, declared []string) Plan {
	v, tools, refused := ownView(in, declared)
	p.View, p.Unkept = v, dedupe(refused) // not cleanAbs, which drops "/"
	// Protect these in place, after hidden paths have been removed, rather
	// than binding their original contents back into the view.
	p.ReadOnly = cleanAbs(append(p.ReadOnly, v.ReadOnly...))
	var writes []string
	for _, k := range v.Keep {
		if !k.ReadOnly {
			writes = append(writes, k.Path)
		}
	}
	real := func(path string) bool { return !under(path, v.Roots...) || under(path, writes...) }
	p.Seal, p.LinkParents = filterPaths(p.Seal, real), filterPaths(p.LinkParents, real)
	// A socket in an empty root is out of view, and keeping it so would rebuild
	// the root in memory.
	var seen []string
	for _, k := range v.Keep {
		seen = append(seen, k.Path)
	}
	p.Sockets = filterPaths(p.Sockets, func(s string) bool { return !under(s, v.Roots...) || under(s, seen...) })
	p.Passthrough = nil
	var overlays []Overlay
	for _, o := range p.Overlay {
		if !under(o.Path, v.Roots...) && !holdsAny(o.Path, v.Roots) {
			overlays = append(overlays, o)
		}
	}
	p.Overlay = dedupeOverlays(append(overlays, tools...))
	return p
}

// maxNestedDirs is how many directories nestedCheckouts looks in. A variable
// for the tests.
var maxNestedDirs = 200_000

var errTooManyDirs = errors.New("it has too many directories to look through")

// nestedCheckouts lists the checkouts in root's own tree, the shallowest first.
// Unlike discoverCheckouts it leaves nothing out: what it does not find, the
// command can read. A tree it cannot look through is an error.
func nestedCheckouts(root string) ([]string, error) {
	root = canonicalDir(root)
	nestedCache.Lock()
	hit, ok := nestedCache.hits[root]
	nestedCache.Unlock()
	if ok && time.Since(hit.at) < discoverCacheTTL {
		return hit.found, hit.err
	}
	found, err := findNested(root)
	nestedCache.Lock()
	nestedCache.hits[root] = nestedHit{at: time.Now(), found: found, err: err}
	nestedCache.Unlock()
	return found, err
}

type nestedHit struct {
	at    time.Time
	found []string
	err   error
}

var nestedCache = struct {
	sync.Mutex
	hits map[string]nestedHit
}{hits: map[string]nestedHit{}}

func findNested(root string) ([]string, error) {
	var out []string
	visited := 0
	for level := []string{root}; len(level) > 0; {
		var next []string
		for _, dir := range level {
			if visited++; visited > maxNestedDirs {
				return nil, errTooManyDirs
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				// Another user's directory is closed to the command too. One
				// that lacks its own owner's rights is one chmod away from it.
				if fi, statErr := os.Lstat(dir); statErr == nil && (!os.IsPermission(err) || fi.Mode().Perm()&0o500 != 0o500) {
					return nil, fmt.Errorf("%s cannot be read", dir)
				}
				continue
			}
			for _, e := range entries {
				if !e.IsDir() || e.Name() == ".git" {
					continue
				}
				child := filepath.Join(dir, e.Name())
				if _, err := os.Lstat(filepath.Join(child, ".git")); err == nil {
					out = append(out, child)
				}
				next = append(next, child)
			}
		}
		level = next
	}
	return out, nil
}

// gitIdentity is a git config with the user's name and address from theirs.
func gitIdentity(home string) string {
	var b strings.Builder
	seen := map[string]string{}
	for _, rel := range []string{".config/git/config", ".gitconfig"} {
		raw, err := os.ReadFile(filepath.Join(home, rel))
		if err != nil {
			continue
		}
		for _, e := range parseGitConfig(raw) {
			if e.section == "user" && (e.key == "name" || e.key == "email") {
				seen[e.key] = e.value
			}
		}
	}
	for _, key := range []string{"name", "email"} {
		if value := seen[key]; value != "" && !strings.ContainsAny(value, "\n\r\x00") {
			value = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
			b.WriteString("[user]\n\t" + key + " = \"" + value + "\"\n")
		}
	}
	return b.String()
}

// holdsAny reports whether dir is one of paths or holds one.
func holdsAny(dir string, paths []string) bool {
	return dir != "" && len(filterPaths(paths, func(p string) bool { return under(p, dir) })) > 0
}

func filterPaths(in []string, keep func(string) bool) []string {
	var out []string
	for _, p := range in {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}

// namesCheckout reports whether the git directory a linked checkout names is
// that repository's entry for this very checkout: <common>/worktrees/<name>,
// whose own gitdir file names the checkout. The checkout's .git file and the
// entry's commondir can be rewritten by a command that works there; an entry
// in a repository it does not have cannot.
func namesCheckout(checkout string) bool {
	raw, err := os.ReadFile(filepath.Join(checkout, ".git"))
	if err != nil {
		return false
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return false
	}
	if dir = strings.TrimSpace(dir); !filepath.IsAbs(dir) {
		dir = filepath.Join(checkout, dir)
	}
	dir = canonicalDir(dir)
	back, err := os.ReadFile(filepath.Join(dir, "gitdir"))
	if err != nil {
		return false
	}
	at := strings.TrimSpace(string(back))
	if !filepath.IsAbs(at) {
		at = filepath.Join(dir, at)
	}
	common, _ := commonDir(checkout)
	return filepath.Base(filepath.Dir(dir)) == "worktrees" && filepath.Dir(filepath.Dir(dir)) == common &&
		filepath.Base(at) == ".git" && canonicalDir(filepath.Dir(at)) == canonicalDir(checkout)
}

// dedupeKept is in by path, the shallowest first. One named twice is writable
// when either says so.
func dedupeKept(in []Kept) []Kept {
	at := map[string]int{}
	var out []Kept
	for _, k := range in {
		k.Path = filepath.Clean(k.Path)
		if i, ok := at[k.Path]; ok {
			out[i].ReadOnly = out[i].ReadOnly && k.ReadOnly
			out[i].Own = out[i].Own || k.Own
			continue
		}
		at[k.Path] = len(out)
		out = append(out, k)
	}
	sort.SliceStable(out, func(i, j int) bool { return depthOf(out[i].Path) < depthOf(out[j].Path) })
	return out
}

// ownFilesNotice is what a command with `files: own` is told when it failed. It
// does not say whether a path it missed exists.
const ownFilesNotice = "credsandbox: this command runs with `files: own` and saw only its own files. A path outside its checkout, " +
	"its scratch directory and what its workflow declared looks missing even when it is there. " +
	"If the command needs one, the workflow names it in `readable`.\n"
