// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// What a later run executes or believes.
//
// Hiding the credential files keeps a credentials-none command from READING a
// secret. It does nothing about a command that WRITES somewhere a later,
// credentialed command looks: the daemon binary that git runs as its credential
// helper, the git config that names it, the shared project checkouts every
// workflow fetches into and runs scripts from, and the Go build and module
// caches every later build trusts. A command that may not hold a credential
// could plant code in any of them and have the next credentialed step run it
// (Reliant bug e433fa60). PlanFor closes those:
//
//   - read-only: the daemon's binary and /daemon-bin, every credential helper
//     the git and forge config name, the user's git, Go and shell config, the
//     daemon's own config and the files it trusts, and every shared project
//     checkout that is not the command's own (its .git included);
//   - private: the Go build and module caches, the golangci-lint cache, the
//     pinned-forge and forge tool caches, pnpm's stores, and every directory
//     on PATH the daemon's user can write. The command reads them as they are
//     and writes to an overlay that is its own and is discarded when it
//     exits, so a warm cache stays warm and nothing it writes reaches a later
//     build. So is ~/.forge, which holds forge's release ledger;
//   - sealed: a trusted file that does not exist yet (~/.gitconfig on a fresh
//     machine) cannot be created for real, because its directory is rebuilt
//     and anything new in it is gone when the command exits.
//
// "The command's own" is the checkout that holds its working directory and,
// when it runs in a Reliant worktree, every checkout of that worktree. A step
// that must write a shared checkout runs in it (its working directory), names
// it in its run node's writable_checkouts (a checkout, or a directory inside
// one), or runs with credentials.

// managedProjectsDir is where a Reliant cloud machine keeps its project
// checkouts (internal/handlers/project). A variable for the tests.
var managedProjectsDir = "/home/workspace/projects"

// daemonBinDir is the directory a cloud machine's daemon binary is mounted at,
// and the binary is also the git credential helper. A variable for the tests.
var daemonBinDir = "/daemon-bin"

// readOnlyReliantRel are the daemon's own config and the files it trusts under
// ~/.reliant, beside the credentials that are hidden and the worktrees that
// are not touched: its config, MCP servers (commands it starts), presets,
// workflows, the usr-local tree mounted at /usr/local, and the packages it
// installs at boot.
var readOnlyReliantRel = []string{
	".reliant/config.yaml", ".reliant/mcp.json", ".reliant/presets", ".reliant/workflows",
	".reliant/project-meta.yaml", ".reliant/instance.json", ".reliant/usr-local",
	".reliant/system-packages", ".reliant/bin",
	// The daemon's update state and the program an update can put back.
	".reliant/upgrade",
	".config/reliant",
}

// sealedHomeRel are trusted home files that a credentials-none command must not
// create when they are absent: git's and Go's config, and the files every
// shell sources.
var sealedHomeRel = []string{
	".gitconfig", ".config/git", ".config/go/env",
	".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".zshenv", ".zprofile",
}

// projectTrustRel are the files under a project root that is not itself a
// checkout which every chat and workflow in the project loads: its workflows,
// skills, presets and MCP servers, and its memory file. They are read-only
// even when the root is the command's working directory: they are config, not
// work.
var projectTrustRel = []string{".reliant", "reliant.md"}

// runtimeRoot is where the machine's and the user's services put their sockets.
// A command sees only what it needs there. A variable for the tests.
var runtimeRoot = "/run"

// runtimeKeep is what a command sees under runtimeRoot: name resolution, the
// system log, lock files, devices, and the directories some distributions keep
// programs and drivers in. "systemd" is listed by its entries, for its own.
var runtimeKeep = map[string]bool{
	"systemd/resolve": true, "systemd/journal": true, "resolvconf": true, "NetworkManager": true,
	"connman": true, "udev": true, "lock": true, "shm": true, "media": true,
	"current-system": true, "booted-system": true, "wrappers": true, "opengl-driver": true,
}

// runtimeHidden is everything else under root that is there when the command
// starts. Links are left: their targets are hidden or kept under their own
// names.
func runtimeHidden(root string) []string {
	var out []string
	var walk func(rel string)
	walk = func(rel string) {
		entries, err := os.ReadDir(filepath.Join(root, rel))
		if err != nil {
			return
		}
		for _, e := range entries {
			name := filepath.Join(rel, e.Name())
			switch {
			case runtimeKeep[name] || e.Type()&os.ModeSymlink != 0:
			case name == "systemd":
				walk(name)
			default:
				out = append(out, filepath.Join(root, name))
			}
		}
	}
	walk("")
	return out
}

// scratchDirs are shared directories other processes create files in all the
// time. A file hidden inside one is covered in place; rebuilding the directory
// would make everything the command created there vanish when it exits.
var scratchDirs = map[string]bool{"/tmp": true, "/var/tmp": true, "/dev/shm": true, "/run/shm": true, "/run": true}

// keepsRuntime reports whether a command sees the entry name of Plan.Runtime,
// a path relative to it. A link stays: what it points at is kept or hidden
// under its own name.
func keepsRuntime(name string, link bool) bool {
	return link || runtimeKeep[name] || name == "systemd"
}

// engineSockets are the container engines' sockets env names
// (daemonpolicy.EngineSockets), and where the ones that are links lead, each
// by its real directory.
func engineSockets(env []string) []string {
	var out []string
	for _, s := range daemonpolicy.EngineSockets(func(name string) string { return envValue(env, name) }) {
		_, real := resolveLinks(s)
		out = append(out, filepath.Join(canonicalDir(filepath.Dir(s)), filepath.Base(s)), real)
	}
	return cleanAbs(out)
}

// nearestDir is the nearest directory above path that exists.
func nearestDir(path string) string {
	d := filepath.Dir(path)
	for d != "/" {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		d = filepath.Dir(d)
	}
	return d
}

// engineConflict reports whether the directory of an engine's socket cannot be
// rebuilt without it: "/", a directory the kernel fills, or one inside
// outputs, where what the command creates must persist.
func engineConflict(socket, runtime string, outputs []string) bool {
	d := nearestDir(socket)
	if scratchDirs[d] || (runtime != "" && under(socket, canonicalDir(runtime))) {
		return false
	}
	return d == "/" || under(d, "/dev", "/proc", "/sys") || under(d, outputs...)
}

// planEnv is what PlanFor reads about the process and the command.
type planEnv struct {
	home string
	cwd  string
	env  []string // the command's environment
	// daemonEnv is the daemon's own environment, which later commands run
	// with. It names caches and config that a credentials-none command's
	// filtered one does not (npm_config_cache, FORGE_STORAGE_POLICY), or that
	// the command was given another value for.
	daemonEnv    []string
	executable   string
	projectsDir  string
	daemonBinDir string
	// ledgerHome is where the daemon's own FORGE_LEDGER_HOME puts forge's
	// release ledger ("" for ~/.forge/ledger).
	ledgerHome string
	daemonCwd  string // base for the daemon's relative ledger home
	// optIn are the directories the command declared it writes
	// (Writable.Paths, absolute). What may be named is decided in one place,
	// writableFor; anything else is Plan.Rejected.
	optIn []string
	// handOffsOnly is Writable.HandOffsOnly.
	handOffsOnly bool
	// files is Writable.Files.
	files *OwnFiles
}

// Writable is what a credentials-none command declared it writes beyond its
// own checkout and working directory: a run node's writable_checkouts, or the
// writable_checkouts a workflow bound on an agent's shell. Either way the
// workflow wrote it, never a model (the shell tool takes it only from a run
// step or a bound parameter), and the same rules decide what it may name.
type Writable struct {
	// Paths are shared project checkouts or directories inside one, and
	// hand-off directories inside a cache root (cacheRootOverlays). Relative
	// ones are relative to the command's directory.
	Paths []string
	// HandOffsOnly limits Paths to hand-off directories. Set for an agent's
	// shell: its commands are the model's, so a binding there may give it
	// its own scratch clone to commit in, never a shared checkout.
	HandOffsOnly bool
	// Files is `files: own`, nil for a command that sees the user's files
	// (ownfiles.go).
	Files *OwnFiles
}

// PlanFor is the plan for a credentials-none command with working directory
// dir (empty: this process's) and environment env (nil: this process's), which
// declared writable.
func PlanFor(dir string, env []string, writable Writable) Plan {
	if env == nil {
		env = os.Environ() //nolint:forbidigo // a command with no environment of its own inherits this process's
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	home, _ := os.UserHomeDir()
	self, _ := os.Executable()
	var optIn []string
	for _, w := range writable.Paths {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		if !filepath.IsAbs(w) {
			w = filepath.Join(dir, w)
		}
		optIn = append(optIn, w)
	}
	daemonCwd, _ := os.Getwd()
	base := DefaultPlan()
	// Hidden by name too, for the other paths the disk they are on has.
	base.Hide = cleanAbs(append(base.Hide, runtimeHidden(runtimeRoot)...))
	base.Runtime = runtimeRoot
	return buildPlan(base, planEnv{
		home: home, cwd: dir, env: env, executable: self,
		daemonEnv:   os.Environ(), //nolint:forbidigo // where the caches and config later commands use are; not configuration
		projectsDir: managedProjectsDir, daemonBinDir: daemonBinDir, optIn: optIn,
		ledgerHome: os.Getenv("FORGE_LEDGER_HOME"), //nolint:forbidigo // where later forge commands keep their ledger; not configuration
		daemonCwd:  daemonCwd, handOffsOnly: writable.HandOffsOnly, files: writable.Files,
	})
}

// optInKind is what a declared writable directory turned out to be.
type optInKind int

const (
	optInRejected       optInKind = iota
	optInOwn                      // inside what the command writes anyway: nothing to do
	optInHandOff                  // a hand-off inside a cache root: kept real (Passthrough)
	optInSharedCheckout           // a shared checkout itself: the command's own
	optInInsideShared             // a directory inside a shared checkout: a carve-out
)

// writableFor is the one rule for what a declared writable directory w may
// be, for a run node's and a bound agent shell's alike. Never the daemon's
// binary, git or daemon config, a credential helper or a tool cache: those are
// not checkouts or hand-offs, so they are rejected.
func writableFor(w string, handOffsOnly bool, own, shared []string, cwd string, cwdOwn bool, roots, tools []Overlay) optInKind {
	if under(w, own...) {
		return optInOwn
	}
	// Before the working directory: a shared checkout inside it (the
	// multi-repo root a command starts in) is read-only all the same.
	for _, s := range shared {
		switch {
		case handOffsOnly && under(w, s):
			return optInRejected
		case w == s:
			return optInSharedCheckout
		case under(w, s):
			return optInInsideShared
		}
	}
	switch {
	case handOffDir(w, roots, tools):
		return optInHandOff
	case cwdOwn && under(w, cwd):
		return optInOwn
	}
	return optInRejected
}

func buildPlan(base Plan, in planEnv) Plan {
	p := base
	cwd := canonicalDir(in.cwd)
	home := in.home

	var ro, seal []string
	if in.daemonBinDir != "" {
		ro = append(ro, in.daemonBinDir)
	}
	if in.executable != "" {
		ro = append(ro, in.executable)
		if real, err := filepath.EvalSymlinks(in.executable); err == nil {
			ro = append(ro, real)
		}
	}
	envs := [][]string{in.env, in.daemonEnv}
	var helpersPresent, helpersAbsent, helpersAbsentPath, configPaths []string
	for _, env := range envs {
		present, absent, absentPath := credentialHelpers(home, env)
		helpersPresent = append(helpersPresent, present...)
		helpersAbsent = append(helpersAbsent, absent...)
		helpersAbsentPath = append(helpersAbsentPath, absentPath...)
		configPaths = append(configPaths, trustedConfigPaths(home, env)...)
	}
	ro = append(ro, helpersPresent...)
	// One that is absent is read-only too, should it appear before the command
	// starts, and sealed below.
	ro = append(ro, helpersAbsentPath...)
	if home != "" {
		for _, rel := range readOnlyReliantRel {
			ro = append(ro, filepath.Join(home, rel))
			seal = append(seal, filepath.Join(home, rel))
		}
		for _, rel := range sealedHomeRel {
			ro = append(ro, filepath.Join(home, rel))
			seal = append(seal, filepath.Join(home, rel))
		}
	}
	// Go's and git's own config wherever the environment puts it, by the
	// same lookup they use (and goEnvFile reads): GOENV, else
	// $XDG_CONFIG_HOME/go/env; $XDG_CONFIG_HOME/git. The home's defaults are
	// above.
	for _, p := range configPaths {
		ro = append(ro, p)
		seal = append(seal, p)
	}

	// The command's own checkouts.
	own := ownCheckouts(cwd, home)
	isOwn := func(path string) bool {
		for _, o := range own {
			if path == o {
				return true
			}
		}
		return false
	}

	// The shared ones: every checkout of the machine's projects, and the main
	// checkout behind each of the command's own worktrees.
	var shared []string
	if in.projectsDir != "" {
		shared = append(shared, discoverCheckouts(in.projectsDir)...)
		for _, root := range projectRoots(in.projectsDir) {
			for _, rel := range projectTrustRel {
				ro = append(ro, filepath.Join(root, rel))
			}
		}
	}
	commons := map[string]string{} // a linked own checkout's git directory -> its main checkout
	for _, o := range own {
		common, linked := commonDir(o)
		if !linked {
			continue
		}
		if main := mainCheckout(common); main != "" {
			shared = append(shared, main)
			commons[common] = main
		}
	}
	var hidden []string
	for _, h := range p.Hide {
		hidden = append(hidden, canonicalDir(h))
	}
	var tools, roots []Overlay
	var policies []string
	for i, env := range envs {
		found := cacheOverlays(home, env)
		found = append(found, pathOverlays(env, home)...)
		found = append(found, laterReadOverlays(home, env)...)
		if i > 0 {
			// Not where this command's own tools look (Overlay.Env), and one
			// inside a hidden directory (a credentialed command's pnpm store)
			// is out of its reach already.
			seen := found[:0]
			for _, o := range found {
				if _, path := resolveLinks(o.Path); !under(path, hidden...) {
					o.Env = ""
					seen = append(seen, o)
				}
			}
			found = seen
		}
		tools = append(tools, found...)
		roots = append(roots, cacheRootOverlays(home, env)...)
		if policy := envValue(env, "FORGE_STORAGE_POLICY"); filepath.IsAbs(policy) {
			ro = append(ro, policy)
			seal = append(seal, policy)
			policies = append(policies, policy)
		}
	}
	// Every root and cache by its real path, as an opt-in is classified; one
	// reached through a link to nothing by the path the link names, which is
	// where a command would make it. The links are kept as they are, below.
	var toolLinks []string
	for _, set := range [][]Overlay{tools, roots} {
		for i := range set {
			links, path := resolveLinks(set[i].Path)
			toolLinks = append(toolLinks, links...)
			set[i].Path = path
		}
	}
	// Records are never a writable hand-off, even in the command's own tree.
	// Keep their lexical paths for link protection and classify by real paths.
	records := forgeRecordOverlays(home, in.ledgerHome, cwd, in.daemonCwd)
	var recordPaths []string
	for _, o := range records {
		_, path := resolveLinks(o.Path)
		recordPaths = append(recordPaths, path)
	}
	overlapsRecords := func(w string) bool {
		for _, path := range recordPaths {
			if under(w, path) || under(path, w) {
				return true
			}
		}
		return false
	}
	// The working directory is the command's own unless it is the home or
	// above it: a command started in ~ does not own ~/.cache.
	cwdOwn := cwd != "" && (home == "" || !under(home, cwd))

	// An opt-in naming a shared checkout makes it the command's own; one
	// inside a shared checkout is a carve-out of it; one inside a cache root
	// stays real there (below). Anything else is refused.
	// declared are the directories its writable_checkouts named: outputs a
	// later step reads, so what it writes there must persist.
	var writable, handOffs, rejected, declared []string
	shared = dedupe(shared)
	ownBefore := append([]string(nil), own...)
	for _, w := range in.optIn {
		w = canonicalDir(w)
		if overlapsRecords(w) {
			rejected = append(rejected, w)
			continue
		}
		switch writableFor(w, in.handOffsOnly, ownBefore, shared, cwd, cwdOwn, roots, tools) {
		case optInSharedCheckout:
			own = append(own, w)
			declared = append(declared, w)
		case optInInsideShared:
			writable = append(writable, w)
			declared = append(declared, w)
		case optInHandOff:
			handOffs = append(handOffs, w)
			declared = append(declared, w)
		case optInRejected:
			rejected = append(rejected, w)
		case optInOwn:
			// Writable anyway, but declared written all the same: a helper
			// there conflicts rather than being sealed over its output.
			declared = append(declared, w)
		}
	}
	readOnlyShared := map[string]bool{}
	for _, s := range shared {
		if !isOwn(s) {
			ro = append(ro, s)
			readOnlyShared[s] = true
		}
	}
	for common, main := range commons {
		if !readOnlyShared[main] {
			continue
		}
		// git in a linked worktree writes the shared repository's objects,
		// refs and logs and its own entry under worktrees/; it never needs to
		// write the config or the hooks, which decide what git runs in the
		// shared checkout and every other worktree of it.
		writable = append(writable, common)
		ro = append(ro, filepath.Join(common, "config"), filepath.Join(common, "hooks"))
	}
	// A carve-out matters only inside something read-only; the command's own
	// checkout nested in a shared one (a repository inside a multi-repo root
	// that is itself a checkout) is the other case.
	writable = append(writable, own...)

	roAll := cleanAbs(append(append([]string(nil), p.ReadOnly...), ro...))
	var keep []Overlay
	for _, o := range append(tools, roots...) {
		if under(o.Path, own...) || (cwdOwn && under(o.Path, cwd)) {
			continue // the command's own tools
		}
		if under(o.Path, roAll...) {
			continue // read-only already, which is stricter
		}
		keep = append(keep, o)
	}

	// Also where the command's checkout holds it (a home that is a dotfiles
	// repository): a step's work is never in there.
	for _, o := range records {
		_, o.Path = resolveLinks(o.Path)
		// A read-only ancestor may have writable checkout carve-outs. Records
		// need their own protection after those, just as after passthroughs.
		keep = append(keep, o)
	}

	// What stays real inside a private cache root: the command's own
	// checkouts and working directory, the hand-off directories its run node
	// named (writable_checkouts), and the heavy-slot locks every command on
	// the machine queues on. A named directory is one strictly inside a cache
	// root and apart from the tool caches, so an opt-in cannot make the Go
	// build cache, the module cache or a pinned forge real again.
	var pass []string
	if cwdOwn {
		pass = append(pass, cwd)
	}
	pass = append(pass, own...)
	if slots := slotDir(in.env); slots != "" {
		pass = append(pass, slots)
	}
	pass = append(pass, handOffs...)
	var keptRoots []string
	for _, o := range keep {
		if o.Notice {
			keptRoots = append(keptRoots, o.Path)
		}
	}
	var passthrough []string
	for _, w := range cleanAbs(pass) {
		if under(w, recordPaths...) {
			continue // never bind real records back over their protection
		}
		for _, r := range keptRoots {
			if w != r && under(w, r) {
				passthrough = append(passthrough, w)
				break
			}
		}
	}

	// A helper not on PATH yet must not be creatable where a credentialed git
	// would find it: in a directory kept private it cannot outlive the
	// command anyway; in one of the home's, or the command's own, that is not,
	// it is sealed. System directories are the system's, which the daemon's
	// user cannot write.
	var keptPaths []string
	for _, o := range keep {
		keptPaths = append(keptPaths, o.Path)
	}
	// What is real and writable inside a kept or read-only directory: the
	// Passthrough ones bound back over a private overlay, and the carve-outs
	// inside a read-only one. A helper there is as plantable as anywhere.
	exposed := append(append([]string(nil), passthrough...), cleanAbs(append(append([]string(nil), p.Writable...), writable...))...)
	protected := func(d string) bool {
		return (under(d, keptPaths...) || under(d, roAll...)) && !under(d, exposed...)
	}
	// One in a declared hand-off or carve-out cannot be sealed: sealing
	// rebuilds the directory above it, so the output the command declared it
	// writes there would be gone when it exits. The two promises conflict,
	// and Wrap refuses the command (Plan.Conflicts).
	declared = cleanAbs(declared)
	var conflicts []string
	for _, c := range helpersAbsent {
		d := filepath.Dir(c)
		switch {
		case protected(d):
		case under(d, declared...):
			conflicts = append(conflicts, c)
		case under(d, exposed...) || (home != "" && under(d, home)) || under(d, own...) || (cwdOwn && under(d, cwd)):
			seal = append(seal, c)
		}
	}
	// An absolute helper path that does not exist yet is sealed wherever it
	// is (credentialHelpers); checkSeals refuses the command when its
	// directory is writable and cannot be sealed.
	for _, c := range helpersAbsentPath {
		d := filepath.Dir(c)
		switch {
		case protected(d):
		case under(d, declared...):
			conflicts = append(conflicts, c)
		default:
			seal = append(seal, c)
		}
	}

	// A trusted path reached through a symlink is read-only only at its
	// target (makeReadOnly resolves it), so the link itself — or a link
	// anywhere on the way, a linked directory included — could be replaced by
	// the command for a later credentialed git to follow. The directory
	// holding each link is rebuilt (Plan.LinkParents), as a sealed path's is,
	// so a replaced link does not outlive the command. One inside a directory
	// already read-only needs nothing; one in a declared output conflicts.
	trusted := append([]string(nil), helpersPresent...)
	trusted = append(trusted, configPaths...)
	trusted = append(trusted, policies...)
	if home != "" {
		for _, rel := range append(append([]string(nil), readOnlyReliantRel...), sealedHomeRel...) {
			trusted = append(trusted, filepath.Join(home, rel))
		}
	}
	for _, o := range records {
		trusted = append(trusted, o.Path)
	}
	var linkParents []string
	keepLink := func(link string) {
		d := filepath.Dir(link)
		switch {
		case protected(d):
		case under(d, declared...):
			conflicts = append(conflicts, link)
		default:
			linkParents = append(linkParents, d)
		}
	}
	for _, c := range trusted {
		links, missing := followLinks(c)
		for _, link := range links {
			keepLink(link)
		}
		// Past a link to nothing: where it leads must not come to exist either.
		// (A missing file in a linked directory is sealed as itself.)
		if missing != "" && missing != canonicalDir(c) {
			switch d := filepath.Dir(missing); {
			case protected(d):
			case under(d, declared...):
				conflicts = append(conflicts, missing)
			default:
				seal = append(seal, missing)
			}
		}
	}
	// The same for a link on the way to a directory kept private: its overlay
	// is at the target. One in the command's own checkout is its own.
	for _, link := range toolLinks {
		if d := filepath.Dir(link); !under(d, own...) && (!cwdOwn || !under(d, cwd)) {
			keepLink(link)
		}
	}

	outputs := append(append(append([]string(nil), own...), declared...), exposed...)
	if cwdOwn {
		outputs = append(outputs, cwd)
	}
	for _, s := range engineSockets(in.daemonEnv) {
		if engineConflict(s, p.Runtime, outputs) {
			p.EngineConflicts = append(p.EngineConflicts, s)
		} else {
			p.Sockets = append(p.Sockets, s)
		}
	}
	// One only the command's environment names, in its own directory, is that
	// of an engine the command starts itself.
	for _, s := range engineSockets(in.env) {
		if !engineConflict(s, p.Runtime, outputs) {
			p.Sockets = append(p.Sockets, s)
		}
	}
	p.Sockets, p.EngineConflicts = cleanAbs(p.Sockets), cleanAbs(p.EngineConflicts)
	p.Outputs = cleanAbs(append(p.Outputs, outputs...))
	p.ReadOnly = roAll
	p.LinkParents = cleanAbs(append(p.LinkParents, linkParents...))
	p.Seal = cleanAbs(append(p.Seal, seal...))
	p.Writable = onlyUnderReadOnly(cleanAbs(append(p.Writable, writable...)), p.ReadOnly)
	p.Overlay = dedupeOverlays(append(p.Overlay, keep...))
	p.Passthrough = cleanAbs(append(p.Passthrough, passthrough...))
	p.Rejected = cleanAbs(append(p.Rejected, rejected...))
	p.Conflicts = cleanAbs(append(p.Conflicts, conflicts...))
	if in.files != nil {
		p = restrictToOwn(p, in, declared)
	}
	return p
}

// cacheRootOverlays are the user's cache directories as a whole: ~/.cache and
// XDG_CACHE_HOME. Besides the tools' caches (cacheOverlays) they hold what a
// workflow's steps hand one another (a credentialed step fetches into
// $XDG_CACHE_HOME/<pipeline>/<run>, an uncredentialed one reads it), so a
// credentials-none command reads them as they are and writes them privately:
// it cannot change a hand-off of its own run's or of another run running beside
// it. A step that must write a hand-off a later step reads names it in its run
// node's writable_checkouts (Plan.Passthrough). Notice: the command is told,
// as it exits, what it wrote there and lost.
func cacheRootOverlays(home string, env []string) []Overlay {
	var out []Overlay
	if v := envValue(env, "XDG_CACHE_HOME"); filepath.IsAbs(v) {
		out = append(out, Overlay{Path: filepath.Clean(v), Cache: true, Notice: true})
	}
	if home != "" {
		out = append(out, Overlay{Path: filepath.Join(home, ".cache"), Cache: true, Notice: true})
	}
	return out
}

// handOffDir reports whether an opt-in w may make a directory inside a private
// cache root real: strictly inside one, and neither inside nor holding a tool
// cache.
func handOffDir(w string, roots, tools []Overlay) bool {
	inRoot := false
	for _, r := range roots {
		if w != r.Path && under(w, r.Path) {
			inRoot = true
		}
	}
	if !inRoot {
		return false
	}
	for _, t := range tools {
		if under(w, t.Path) || under(t.Path, w) {
			return false
		}
	}
	return true
}

// slotDir is where the machine's heavy slots are (forge/pkg/hostslot): lock
// files every command queues on, so they must be the real ones.
func slotDir(env []string) string {
	if d := envValue(env, "FORGE_SLOTS_DIR"); filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	cache := envValue(env, "XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) {
		home := envValue(env, "HOME")
		if !filepath.IsAbs(home) {
			return ""
		}
		cache = filepath.Join(home, ".cache")
	}
	return filepath.Join(cache, "forge", "slots")
}

// ownCheckouts are the checkout holding cwd and, when cwd is in a Reliant
// worktree (~/.reliant/worktrees/<project>/<name>/), every checkout of it;
// when cwd is a group chat's folder (~/.reliant/group-workspaces/<chat>/,
// internal/groupworkspace), every checkout its links point to, as each would
// be the command's own had it started there.
func ownCheckouts(cwd, home string) []string {
	var own []string
	if c := checkoutRoot(cwd); c != "" {
		own = append(own, c)
	}
	if home != "" {
		own = append(own, groupFolderCheckouts(cwd, home)...)
	}
	if home != "" {
		wts := canonicalDir(filepath.Join(home, ".reliant", "worktrees"))
		if rel, err := filepath.Rel(wts, cwd); err == nil && !strings.HasPrefix(rel, "..") {
			if parts := strings.Split(rel, string(filepath.Separator)); len(parts) >= 2 {
				ws := filepath.Join(wts, parts[0], parts[1])
				own = append(own, ws)
				own = append(own, discoverCheckouts(ws)...)
			}
		}
	}
	return dedupe(own)
}

// groupFolderCheckouts are the checkouts behind the links of the group
// chat's folder cwd is in or at, by their real paths; none when cwd is not in
// one. Only cwd's own folder: never another chat's.
func groupFolderCheckouts(cwd, home string) []string {
	root := canonicalDir(filepath.Join(home, ".reliant", "group-workspaces"))
	rel, err := filepath.Rel(root, cwd)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil
	}
	folder := filepath.Join(root, strings.Split(rel, string(filepath.Separator))[0])
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join(folder, e.Name()))
		if err != nil {
			continue
		}
		if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
			continue
		}
		if c := checkoutRoot(target); c != "" {
			out = append(out, c)
		}
		out = append(out, discoverCheckouts(target)...)
	}
	return out
}

// checkoutRoot is the nearest directory at or above dir that holds a .git
// entry, or "".
func checkoutRoot(dir string) string {
	for d := dir; d != "" && d != "/" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
	}
	return ""
}

// commonDir is the git directory a checkout shares with its main checkout,
// and whether the checkout is a linked worktree (its .git a file naming it).
func commonDir(checkout string) (string, bool) {
	dotgit := filepath.Join(checkout, ".git")
	fi, err := os.Lstat(dotgit)
	if err != nil || fi.IsDir() {
		return dotgit, false
	}
	raw, err := os.ReadFile(dotgit)
	if err != nil {
		return "", false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return "", false
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(checkout, gitdir)
	}
	common := gitdir
	if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common = strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
	}
	return canonicalDir(filepath.Clean(common)), true
}

// mainCheckout is the checkout whose .git is common, or "" for a bare one.
func mainCheckout(common string) string {
	if filepath.Base(common) != ".git" {
		return ""
	}
	return filepath.Dir(common)
}

// Discovery is bounded: project roots and their children, and the checkouts
// nested directly inside a checkout (a multi-repo root that is itself a
// repository). A checkout's own tree is never walked.
const (
	discoverDepth    = 3
	discoverMaxDirs  = 2000
	discoverCacheTTL = 15 * time.Second
)

var discoverCache = struct {
	sync.Mutex
	at   map[string]time.Time
	hits map[string][]string
}{at: map[string]time.Time{}, hits: map[string][]string{}}

// discoverCheckouts lists the checkouts under root, the shallowest first.
func discoverCheckouts(root string) []string {
	root = canonicalDir(root)
	discoverCache.Lock()
	if at, ok := discoverCache.at[root]; ok && time.Since(at) < discoverCacheTTL {
		out := discoverCache.hits[root]
		discoverCache.Unlock()
		return out
	}
	discoverCache.Unlock()

	var out []string
	visited := 0
	var walk func(dir string, depth int, inCheckout bool)
	walk = func(dir string, depth int, inCheckout bool) {
		if visited >= discoverMaxDirs {
			return
		}
		visited++
		isCheckout := false
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, dir)
			isCheckout = true
		}
		if inCheckout || depth >= discoverDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				continue
			}
			walk(filepath.Join(dir, name), depth+1, isCheckout)
		}
	}
	if fi, err := os.Stat(root); err == nil && fi.IsDir() {
		walk(root, 0, false)
	}
	sort.SliceStable(out, func(i, j int) bool { return depthOf(out[i]) < depthOf(out[j]) })

	discoverCache.Lock()
	discoverCache.at[root] = time.Now()
	discoverCache.hits[root] = out
	discoverCache.Unlock()
	return out
}

// projectRoots are the directories directly under the projects directory that
// are not checkouts themselves: multi-repo roots.
func projectRoots(projectsDir string) []string {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		d := filepath.Join(canonicalDir(projectsDir), e.Name())
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			continue
		}
		out = append(out, d)
	}
	return out
}

// credentialHelpers are the programs a later credentialed git or forge runs to
// fetch a credential, as git and forge find them: FORGE_CREDENTIAL_HELPER's
// program, and every helper in the user's and the system's git config. A
// helper that is a path is that file. One that is not is found on PATH by the
// credentialed command: a `!` shell helper's first word as it is, any other
// helper as git-credential-<name> (git's own exec directory, root's, comes
// first and needs nothing). Those are every candidate on the command's PATH:
// existing ones (present) are made read-only; missing ones (absent) must not
// be creatable where they would be found (buildPlan seals them). A helper
// configured as an absolute path that does not exist (absentPath) is sealed
// wherever it is: git runs exactly that file, so whoever creates it first
// supplies every later credentialed command's credential. The config files
// those include (include.path, includeIf.*.path), followed as git follows
// them, are reported the same way: present ones read-only, absent ones as
// absentPath, so neither an included file nor the helper it names can be
// changed or created outside the otherwise protected roots.
func credentialHelpers(home string, env []string) (present, absent, absentPath []string) {
	type helper struct {
		name  string
		shell bool // a `!` helper, or forge's: the name as it is
	}
	var hs []helper
	if v := envValue(env, "FORGE_CREDENTIAL_HELPER"); v != "" {
		var argv []string
		if json.Unmarshal([]byte(v), &argv) == nil && len(argv) > 0 {
			hs = append(hs, helper{name: argv[0], shell: true})
		} else {
			hs = append(hs, helper{name: firstWord(v), shell: true})
		}
	}
	configs := []string{"/etc/gitconfig"}
	if home != "" {
		configs = append(configs, filepath.Join(home, ".gitconfig"), filepath.Join(home, ".config", "git", "config"))
	}
	if cfg := envValue(env, "XDG_CONFIG_HOME"); filepath.IsAbs(cfg) {
		configs = append(configs, filepath.Join(cfg, "git", "config"))
	}
	cfg := gitConfigs{home: home, seen: map[string]bool{}}
	for _, c := range configs {
		cfg.read(c, 0)
		// The config files themselves are as trusted as what they include:
		// one that exists is read-only at its target (makeReadOnly resolves
		// a link), and buildPlan walks the links on the way to it, so a
		// ~/.config/git/config linked to a file elsewhere cannot be
		// rewritten through its target. An absent one is sealed through
		// sealedHomeRel and trustedConfigPaths; /etc's is the system's.
		if _, err := os.Lstat(c); err == nil {
			present = append(present, c)
		}
	}
	for _, h := range cfg.helpers {
		hs = append(hs, helper{name: h.program, shell: h.shell})
	}
	// The files they include are as trusted as the helpers they name: one
	// that exists is read-only, one that does not is sealed wherever it is,
	// as an absent helper path is.
	for _, inc := range cfg.included {
		if _, err := os.Lstat(inc); err == nil {
			present = append(present, inc)
		} else {
			absentPath = append(absentPath, inc)
		}
	}
	var dirs []string
	for _, d := range filepath.SplitList(envValue(env, "PATH")) {
		if filepath.IsAbs(d) {
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	for _, h := range hs {
		switch {
		case h.name == "":
		case filepath.IsAbs(h.name):
			if _, err := os.Lstat(h.name); err == nil {
				present = append(present, h.name)
			} else {
				absentPath = append(absentPath, h.name)
			}
		case strings.ContainsRune(h.name, '/'):
			// Relative to whatever directory the credentialed git runs in:
			// not a path this plan can name.
		case !h.shell && gitBuiltinHelpers[h.name]:
			// git runs its own: nothing on PATH is ever looked up.
		default:
			name := h.name
			if !h.shell {
				name = "git-credential-" + name
			}
			for _, d := range dirs {
				c := filepath.Join(d, name)
				if _, err := os.Lstat(c); err == nil {
					present = append(present, c)
				} else {
					absent = append(absent, c)
				}
			}
		}
	}
	return present, absent, absentPath
}

// followLinks returns every symlink resolving path passes through, each named
// by the path of the link itself: a linked directory on the way, the final
// component, and every link those point at in turn. missing is the path it
// comes to when something on it does not exist, "" when all of it does.
func followLinks(path string) (links []string, missing string) {
	rest := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	cur := "/"
	for hops := 0; len(rest) > 0 && hops < 40; {
		comp := rest[0]
		rest = rest[1:]
		if comp == "" || comp == "." {
			continue
		}
		next := filepath.Join(cur, comp)
		fi, err := os.Lstat(next)
		if err != nil {
			return links, filepath.Join(append([]string{next}, rest...)...)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		target, err := os.Readlink(next)
		if err != nil {
			return links, ""
		}
		hops++
		links = append(links, next)
		if !filepath.IsAbs(target) {
			target = filepath.Join(cur, target)
		}
		rest = append(strings.Split(strings.TrimPrefix(filepath.Clean(target), "/"), "/"), rest...)
		cur = "/"
	}
	return links, ""
}

// resolveLinks is followLinks with the path itself in the end: its real path,
// or the one its links name when nothing is there.
func resolveLinks(path string) (links []string, real string) {
	links, missing := followLinks(path)
	if missing != "" {
		return links, missing
	}
	return links, canonicalDir(path)
}

// gitBuiltinHelpers are the credential helpers git has built in (`helper =
// store` runs `git credential-store`: a git builtin, or in older gits a program
// in git's exec-path, which git puts ahead of PATH). A program of that name on
// PATH is never run, so it is no helper to protect.
var gitBuiltinHelpers = map[string]bool{"store": true, "cache": true}

// gitHelper is one `helper = ...` value of a git config: the program it runs
// and whether it is a `!` shell helper.
type gitHelper struct {
	program string
	shell   bool
}

// gitIncludeMaxDepth is how deep git follows include.path (its own limit).
const gitIncludeMaxDepth = 10

// gitConfigs is what a credentialed git reads of its config files: the
// `helper = ...` values, and every file an include.path or includeIf.*.path
// pulls in (included), which may name helpers of its own.
type gitConfigs struct {
	home     string
	seen     map[string]bool
	helpers  []gitHelper
	included []string
}

// read reads the config file at path and, as git does, the files it
// includes: a relative include is relative to the including file's
// directory, `~/` is the home. Every includeIf is followed whatever its
// condition: a later credentialed git may run where it holds.
func (g *gitConfigs) read(path string, depth int) {
	if depth > gitIncludeMaxDepth || g.seen[path] {
		return
	}
	g.seen[path] = true
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var includes []string
	for _, e := range parseGitConfig(data) {
		switch {
		case e.key == "helper":
			value := e.value
			shell := strings.HasPrefix(value, "!")
			value = strings.TrimPrefix(value, "!")
			if w := firstWord(value); w != "" {
				g.helpers = append(g.helpers, gitHelper{program: w, shell: shell})
			}
		case e.key == "path" && (e.section == "include" || e.section == "includeif"):
			if inc := g.includePath(path, e.value); inc != "" {
				includes = append(includes, inc)
			}
		}
	}
	for _, inc := range includes {
		g.included = append(g.included, inc)
		g.read(inc, depth+1)
	}
}

// includePath is the file an include's path names, from the file at from.
func (g *gitConfigs) includePath(from, value string) string {
	switch {
	case value == "":
		return ""
	case value == "~" || strings.HasPrefix(value, "~/"):
		if g.home == "" {
			return ""
		}
		value = filepath.Join(g.home, strings.TrimPrefix(value, "~"))
	case strings.HasPrefix(value, "~"):
		return "" // another user's home: not one this plan can name
	case !filepath.IsAbs(value):
		value = filepath.Join(filepath.Dir(from), value)
	}
	return filepath.Clean(value)
}

// firstWord is s's first shell word, its single or double quotes removed.
func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if q := s[0]; q == '\'' || q == '"' {
		if end := strings.IndexByte(s[1:], q); end >= 0 {
			return s[1 : 1+end]
		}
		return ""
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

// forgeRecordOverlays are where forge keeps this user's records: ~/.forge (the
// release ledger, the local identity provider's tokens) and the directory the
// daemon's environment names for the ledger. A command reads them as they are.
// Private rather than read-only, because forge takes a lock file in there to
// read the ledger.
func forgeRecordOverlays(home, ledgerHome string, bases ...string) []Overlay {
	var paths, ledgers []string
	if home != "" {
		dir := filepath.Join(home, ".forge")
		paths = append(paths, dir)
		ledger := filepath.Join(dir, "ledger")
		ledgers = append(ledgers, ledger)
		// A link to another disk is not covered by its parent's overlay.
		if links, _ := followLinks(ledger); len(links) > 0 {
			paths = append(paths, ledger)
		}
	}
	if ledgerHome != "" {
		if filepath.IsAbs(ledgerHome) {
			ledgers = append(ledgers, ledgerHome)
			paths = append(paths, ledgerHome)
		} else {
			// Forge uses relative homes unchanged. Protect both the daemon's
			// directory and the command's: either can run a credentialed forge.
			for _, base := range bases {
				if filepath.IsAbs(base) {
					ledger := filepath.Join(base, ledgerHome)
					ledgers = append(ledgers, ledger)
					paths = append(paths, ledger)
				}
			}
		}
	}
	for _, ledger := range dedupe(ledgers) {
		// Forge supports project directories linked outside the ledger home.
		// Preserve those links and overlay their resolved targets as well.
		entries, _ := os.ReadDir(ledger)
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 {
				paths = append(paths, filepath.Join(ledger, e.Name()))
			}
		}
	}
	var out []Overlay
	for _, p := range dedupe(paths) {
		if filepath.IsAbs(p) {
			out = append(out, Overlay{Path: filepath.Clean(p), Cache: true, Records: true})
		}
	}
	return out
}

// cacheOverlays are the shared caches a later build trusts, where the command
// would otherwise write: Go's build and module caches, golangci-lint's, the
// pinned-forge cache, forge's tool cache and pnpm's stores (pnpmStores).
func cacheOverlays(home string, env []string) []Overlay {
	goenv := goEnvFile(home, env)
	lookup := func(name string) string {
		if v := envValue(env, name); v != "" {
			return v
		}
		return goenv[name]
	}
	userCache := envValue(env, "XDG_CACHE_HOME")
	if userCache == "" && home != "" {
		userCache = filepath.Join(home, ".cache")
	}

	var out []Overlay
	gocache := lookup("GOCACHE")
	if gocache == "" && userCache != "" {
		gocache = filepath.Join(userCache, "go-build")
	}
	if gocache != "off" {
		out = append(out, Overlay{Path: gocache, Env: "GOCACHE", Cache: true})
	}
	modcache := lookup("GOMODCACHE")
	if modcache == "" {
		gopath := lookup("GOPATH")
		if gopath == "" && home != "" {
			gopath = filepath.Join(home, "go")
		}
		if first := filepath.SplitList(gopath); len(first) > 0 && first[0] != "" {
			modcache = filepath.Join(first[0], "pkg", "mod")
		}
	}
	out = append(out, Overlay{Path: modcache, Env: "GOMODCACHE", Cache: true})
	lint := envValue(env, "GOLANGCI_LINT_CACHE")
	if lint == "" && userCache != "" {
		lint = filepath.Join(userCache, "golangci-lint")
	}
	out = append(out, Overlay{Path: lint, Env: "GOLANGCI_LINT_CACHE", Cache: true})
	if userCache != "" {
		out = append(out,
			Overlay{Path: filepath.Join(userCache, "reliant", "forge-pinned"), Cache: true},
			Overlay{Path: filepath.Join(userCache, "forge", "tools"), Cache: true},
			Overlay{Path: filepath.Join(userCache, "forge", "pinned"), Cache: true},
		)
	}
	if v := envValue(env, "FORGE_TOOLS_CACHE"); v != "" {
		out = append(out, Overlay{Path: v, Cache: true})
	}
	for _, s := range pnpmStores(home, env) {
		out = append(out, Overlay{Path: s, Cache: true})
	}
	var abs []Overlay
	for _, o := range out {
		if filepath.IsAbs(o.Path) {
			o.Path = filepath.Clean(o.Path)
			abs = append(abs, o)
		}
	}
	return abs
}

// managedToolsDir is a shared tool cache on a Reliant cloud machine. A variable
// for the tests.
var managedToolsDir = "/var/cache/workspace/tools"

// defaultTrustedGoCache is the trusted Go cache forge's cache program reads
// when neither the environment nor GOCACHEPROG names one.
var defaultTrustedGoCache = "/var/cache/workspace/go-build-trusted"

// laterReadOverlays are directories, besides the build caches, that a later
// command runs programs from or builds with: private to a credentials-none
// command, which reads them as they are.
func laterReadOverlays(home string, env []string) []Overlay {
	var out []Overlay
	// Each is created when missing, so that the command is not the one to
	// make it. made is a cache the command itself uses, and one that cannot be
	// created refuses the command; found is a directory later commands use,
	// which is sealed then (Overlay.Optional).
	made := func(path, name string) {
		if filepath.IsAbs(path) {
			out = append(out, Overlay{Path: filepath.Clean(path), Env: name, Cache: true})
		}
	}
	found := func(path string) {
		if filepath.IsAbs(path) {
			out = append(out, Overlay{Path: filepath.Clean(path), Cache: true, Optional: true})
		}
	}
	// installs is found for a directory programs are installed in: the command
	// is told what it wrote there was discarded. A download cache is written by
	// every ordinary command, so it is not reported.
	installs := func(path string) {
		if filepath.IsAbs(path) {
			out = append(out, Overlay{Path: filepath.Clean(path), Cache: true, Optional: true, Tool: true})
		}
	}
	npm := envValue(env, "npm_config_cache")
	if npm == "" && home != "" {
		npm = filepath.Join(home, ".npm")
	}
	made(npm, "npm_config_cache")
	// The trusted half of a Go build cache program's two caches.
	found(envValue(env, "FORGE_GO_TRUSTED_CACHE"))
	prog := envValue(env, "GOCACHEPROG")
	if prog == "" {
		prog = goEnvFile(home, env)["GOCACHEPROG"]
	}
	if fields := strings.Fields(prog); len(fields) > 0 {
		for i, f := range fields {
			if v, ok := strings.CutPrefix(f, "--trusted="); ok {
				found(v)
			} else if f == "--trusted" && i+1 < len(fields) {
				found(fields[i+1])
			}
		}
	}
	found(defaultTrustedGoCache)
	installs(managedToolsDir)
	if home == "" {
		return out
	}
	data := envValue(env, "XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	for _, p := range []string{
		filepath.Join(home, "go", "pkg", "mod"), filepath.Join(home, ".kcl"), filepath.Join(home, ".kube", "cache"),
		filepath.Join(home, ".docker", "buildx"), filepath.Join(home, "go", "pkg", "sumdb"),
		filepath.Join(data, "kcl"), filepath.Join(data, "kubebuilder-envtest"),
		filepath.Join(data, "pnpm", "package-manager-store"),
	} {
		found(p)
	}
	installs(filepath.Join(home, ".local", "bin"))
	installs(filepath.Join(data, "pnpm", "global"))
	return out
}

// pnpmStoreVars are the variables pnpm reads its store-dir setting from, the
// first one set winning.
var pnpmStoreVars = []string{"pnpm_config_store_dir", "npm_config_store_dir"}

// pnpmStores are the pnpm stores a later, credentialed install hard-links
// every package file from: the one the environment names, and pnpm's default
// ($PNPM_HOME/store, else $XDG_DATA_HOME/pnpm/store, else
// ~/.local/share/pnpm/store). A file planted in one is in the node_modules of
// every checkout installed after it. Private to a credentials-none command,
// which still installs: pnpmStoreEnv moves it onto a store of its own mount.
// A store named only in an rc file (store-dir in .npmrc) is not read here.
func pnpmStores(home string, env []string) []string {
	var out []string
	for _, v := range pnpmStoreVars {
		if s := envValue(env, v); s != "" {
			out = append(out, s)
			break
		}
	}
	switch {
	case filepath.IsAbs(envValue(env, "PNPM_HOME")):
		out = append(out, filepath.Join(envValue(env, "PNPM_HOME"), "store"))
	case filepath.IsAbs(envValue(env, "XDG_DATA_HOME")):
		out = append(out, filepath.Join(envValue(env, "XDG_DATA_HOME"), "pnpm", "store"))
	case home != "":
		out = append(out, filepath.Join(home, ".local", "share", "pnpm", "store"))
	}
	return out
}

// pathOverlays are the directories on the command's PATH outside the system's
// own (which the daemon's user cannot write anyway): a binary planted in one
// runs in every later command that names it. Whether the user can write each
// is the Linux side's question (writable).
func pathOverlays(env []string, home string) []Overlay {
	var out []Overlay
	for _, d := range filepath.SplitList(envValue(env, "PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		d = filepath.Clean(d)
		switch d {
		case "/bin", "/sbin", "/usr/bin", "/usr/sbin":
			continue
		}
		out = append(out, Overlay{Path: d, Sealed: home != "" && under(d, home)})
	}
	return out
}

// goEnvPath is the go env -w file as the go command finds it: GOENV ("off": none),
// else $XDG_CONFIG_HOME/go/env, else ~/.config/go/env.
func goEnvPath(home string, env []string) string {
	path := envValue(env, "GOENV")
	switch {
	case path == "off":
		return ""
	case path != "":
		return path
	}
	cfg := envValue(env, "XDG_CONFIG_HOME")
	if !filepath.IsAbs(cfg) {
		cfg = ""
		if home != "" {
			cfg = filepath.Join(home, ".config")
		}
	}
	if cfg == "" {
		return ""
	}
	return filepath.Join(cfg, "go", "env")
}

// trustedConfigPaths are Go's and git's config files outside the home's
// defaults that the environment points them at: the go env -w file
// (goEnvPath) and, with XDG_CONFIG_HOME set, $XDG_CONFIG_HOME/git.
func trustedConfigPaths(home string, env []string) []string {
	var out []string
	if p := goEnvPath(home, env); filepath.IsAbs(p) {
		out = append(out, p)
	}
	if cfg := envValue(env, "XDG_CONFIG_HOME"); filepath.IsAbs(cfg) {
		out = append(out, filepath.Join(cfg, "git"))
	}
	return out
}

// goEnvFile is the go env -w file's settings.
func goEnvFile(home string, env []string) map[string]string {
	path := goEnvPath(home, env)
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

func envValue(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val // the last one wins, as in os/exec
		}
	}
	return strings.TrimSpace(v)
}

// canonicalDir resolves dir's symlinks, or returns it cleaned.
//
// For a path that does not exist (yet), the links are resolved in its longest
// existing ancestor and the rest is appended: a hand-off to be made under a
// cache root reached through a link is classified, and later made and
// mounted, as the path it really is, and one whose existing ancestry leaves
// the roots is seen to.
func canonicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	var rest []string
	for d := dir; ; d = filepath.Dir(d) {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		rest = append(rest, filepath.Base(d))
	}
}

// under reports whether path is one of roots or inside one.
func under(path string, roots ...string) bool {
	for _, r := range roots {
		if r == "" {
			continue
		}
		if path == r || strings.HasPrefix(path, strings.TrimSuffix(r, "/")+"/") {
			return true
		}
	}
	return false
}

// onlyUnderReadOnly keeps the carve-outs that lie strictly inside a read-only
// path: one that does not is writable already.
func onlyUnderReadOnly(writable, readOnly []string) []string {
	var out []string
	for _, w := range writable {
		for _, r := range readOnly {
			if w != r && under(w, r) {
				out = append(out, w)
				break
			}
		}
	}
	return out
}

// dedupeOverlays is in by path, the first of each: a Tool one stays one
// whichever entry said so (~/.local/bin, on PATH too).
func dedupeOverlays(in []Overlay) []Overlay {
	seen := map[string]int{}
	var out []Overlay
	for _, o := range in {
		if o.Path == "" || !filepath.IsAbs(o.Path) {
			continue
		}
		if i, ok := seen[o.Path]; ok {
			out[i].Tool = out[i].Tool || o.Tool
			out[i].Records = out[i].Records || o.Records
			continue
		}
		seen[o.Path] = len(out)
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func depthOf(p string) int { return strings.Count(filepath.Clean(p), string(filepath.Separator)) }

// dedupe is in without its repeats, in order.
func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range in {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
