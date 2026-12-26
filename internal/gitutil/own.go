// Copyright (c) 2026 Reliant Labs

package gitutil

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/reliant-labs/reliant/internal/gitrunner"
	"github.com/reliant-labs/reliant/internal/logging"
)

// The daemon's own git calls (status, diff, worktree add, push, pull) run the
// programs the user's or the system's git config names, and not the ones a
// repository names in its own config or hooks directory, apart from the few
// standard forms in allowedRepoValue. Commands a person or an agent runs are
// theirs and are not affected: they do not come through here.

// Command is a git command the daemon runs on its own behalf in dir.
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return CommandEnv(ctx, dir, nil, args...)
}

// CommandEnv is Command with the environment the command runs in (nil: this
// process's), which decides what config git reads.
func CommandEnv(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	full, skipped, err := ownArgs(ctx, dir, env, args)
	logSkipped(dir, skipped)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = env
	if err != nil {
		cmd.Err = err // Run, Output and CombinedOutput return it; git is not started
	}
	return cmd
}

// Skipped names what the repository configures that the daemon's own calls in
// dir leave out, for an action's result to show.
// action is the git subcommand the action runs; it picks the hooks to name.
func Skipped(ctx context.Context, dir, action string) []string {
	_, skipped, _ := ownArgs(ctx, dir, nil, []string{action})
	return skipped
}

// SkippedNote is Skipped as the line appended to an action's output, or "".
func SkippedNote(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return "\nreliant: not run or not used for this action, because the repository's own git config or hooks directory names it: " +
		strings.Join(skipped, ", ") + ". Run the git command yourself to use it."
}

var loggedSkips sync.Map // dir + "\x00" + item

func logSkipped(dir string, skipped []string) {
	for _, s := range skipped {
		if _, seen := loggedSkips.LoadOrStore(dir+"\x00"+s, true); !seen {
			logging.Warn("git: the repository's own setting is not used by the daemon's git calls", "dir", dir, "setting", s)
		}
	}
}

type configEntry struct {
	scope, key, value string
	caller            bool // one of the command's own -c, which are kept as they are
}

func (e configEntry) fromRepo() bool { return e.scope == "local" || e.scope == "worktree" }

// readConfig lists git's effective config with where each value comes from.
// Listing config starts no program.
func readConfig(ctx context.Context, dir string, env, globals []string) ([]configEntry, error) {
	out, err := configOutput(ctx, dir, env, globals, "--list", "--show-scope", "--includes", "-z")
	if err != nil {
		return readConfigByScope(ctx, dir, env, globals)
	}
	fields := strings.Split(out, "\x00")
	var entries []configEntry
	for i := 0; i+1 < len(fields); i += 2 {
		entries = append(entries, parseEntry(fields[i], fields[i+1]))
	}
	return entries, nil
}

// readConfigByScope is readConfig for a git older than --show-scope (2.26).
func readConfigByScope(ctx context.Context, dir string, env, globals []string) ([]configEntry, error) {
	var entries []configEntry
	for _, scope := range []string{"system", "global", "local", "worktree"} {
		// git config --system reads the file git itself is told to leave out.
		if scope == "system" && noSystemConfig(env) {
			continue
		}
		// Without per-worktree config, --worktree reads the local file again.
		if scope == "worktree" && !slices.ContainsFunc(entries, func(e configEntry) bool {
			return e.scope == "local" && e.key == "extensions.worktreeconfig" && strings.EqualFold(e.value, "true")
		}) {
			continue
		}
		out, err := configOutput(ctx, dir, env, globals, "--"+scope, "--list", "--includes", "-z")
		if err != nil {
			// A scope with no file is an error; an unreadable repository
			// config is one the daemon must not run past.
			if scope == "local" && insideRepository(ctx, dir, env, globals) {
				return nil, fmt.Errorf("reading the git config of %q: %w", dir, err)
			}
			continue
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" {
				entries = append(entries, parseEntry(scope, f))
			}
		}
	}
	return entries, nil
}

// noSystemConfig says whether env (nil: this process's) sets GIT_CONFIG_NOSYSTEM
// to one of git's true values.
func noSystemConfig(env []string) bool {
	if env == nil {
		env = os.Environ() //nolint:forbidigo // the environment git itself would get; not configuration
	}
	value := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_NOSYSTEM="); ok {
			value = v
		}
	}
	return !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(value))
}

func configOutput(ctx context.Context, dir string, env, globals []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append(append(slices.Clone(globals), "config"), args...)...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.Output()
	return string(out), err
}

func parseEntry(scope, field string) configEntry {
	key, value, ok := strings.Cut(field, "\n")
	if !ok {
		value = "true"
	}
	return configEntry{scope: scope, key: key, value: value}
}

// markCallers marks the entries that come from globals' own -c. Git lists those
// last, after the ones the environment sets (GIT_CONFIG_COUNT); both have the
// scope "command".
func markCallers(entries []configEntry, globals []string) {
	n := 0
	for i := 0; i < len(globals); i++ {
		switch globals[i] {
		case "-c":
			n++
			i++
		case "-C":
			i++
		}
	}
	for i := len(entries) - 1; i >= 0 && n > 0 && entries[i].scope == "command"; i-- {
		entries[i].caller = true
		n--
	}
}

func insideRepository(ctx context.Context, dir string, env, globals []string) bool {
	cmd := exec.CommandContext(ctx, "git", append(slices.Clone(globals), "rev-parse", "--git-dir")...)
	cmd.Dir = dir
	cmd.Env = env
	return cmd.Run() == nil
}

// noRepoPrograms are the subcommands that start no program and fetch nothing,
// so they need no look at the config first.
var noRepoPrograms = []string{"check-ref-format", "config"}

// actionHooks are the hooks git would have run for a subcommand, to name in an
// action's result.
var actionHooks = map[string][]string{
	"checkout": {"post-checkout", "post-index-change", "reference-transaction"},
	"commit":   {"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "reference-transaction"},
	"merge":    {"pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-merge", "reference-transaction"},
	"pull":     {"pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-merge", "post-checkout", "pre-rebase", "post-rewrite", "reference-transaction"},
	"push":     {"pre-push", "reference-transaction"},
	"worktree": {"post-checkout", "post-index-change", "reference-transaction"},
}

// looksAtSubmodules are the subcommands that run git inside a submodule, under
// that submodule's config.
var looksAtSubmodules = []string{"add", "checkout", "commit", "diff", "merge", "pull", "stash", "status", "switch", "worktree"}

// protocolDefaults are git's own policies; any other protocol is "user".
var protocolDefaults = map[string]string{"ext": "never", "git": "always", "http": "always", "https": "always", "ssh": "always"}

// splitGlobals splits args into git's own options, the subcommand and the rest.
func splitGlobals(args []string) (globals []string, sub string, rest []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-c" || a == "-C" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return args[:i], a, args[i+1:]
		}
	}
	return args, "", nil
}

// subsectionKey splits "section.subsection.name"; the subsection may hold dots.
func subsectionKey(key string) (section, sub, name string) {
	first, last := strings.Index(key, "."), strings.LastIndex(key, ".")
	if first < 0 {
		return key, "", ""
	}
	if first == last {
		return key[:first], "", key[last+1:]
	}
	return key[:first], key[first+1 : last], key[last+1:]
}

// ownArgs is args with the settings that keep a repository's own programs out,
// and the names of what was left out.
func ownArgs(ctx context.Context, dir string, env, args []string) (full, skipped []string, err error) {
	globals, sub, rest := splitGlobals(args)
	if slices.Contains(noRepoPrograms, sub) {
		return args, nil, nil
	}
	entries, err := readConfig(ctx, dir, env, globals)
	if err != nil {
		return args, nil, err
	}
	markCallers(entries, globals)
	if slices.Contains(looksAtSubmodules, sub) {
		// What -c sets here also applies inside a submodule.
		entries = append(entries, submoduleEntries(ctx, dir, env, globals, 0)...)
	}

	// The last value outside the repository, the environment's included, which
	// is what git would use without the repository's config.
	outside := func(key, fallback string) string {
		for i := len(entries) - 1; i >= 0; i-- {
			if e := entries[i]; e.key == key && !e.fromRepo() && !e.caller {
				return e.value
			}
		}
		return fallback
	}
	var set []string
	var unswitchable []string
	override := func(key, value string) {
		// -c takes the first "=" as the end of the name, so a name holding
		// one cannot be overridden.
		if strings.ContainsAny(key, "=\n") {
			unswitchable = append(unswitchable, key)
		}
		set = append(set, "-c", key+"="+value)
	}

	// A relative hooks path is looked up in the working tree, whoever set it.
	hooks := outside("core.hookspath", os.DevNull)
	if !filepath.IsAbs(hooks) && !strings.HasPrefix(hooks, "~/") {
		hooks = os.DevNull
	}
	override("core.hooksPath", hooks)
	override("core.fsmonitor", outside("core.fsmonitor", "false"))
	override("submodule.recurse", "false")
	override("fetch.recurseSubmodules", "false")
	if hooks == os.DevNull && len(actionHooks[sub]) > 0 {
		names := slices.DeleteFunc(repoHooks(ctx, dir, env, globals), func(n string) bool { return !slices.Contains(actionHooks[sub], n) })
		if len(names) > 0 {
			skipped = append(skipped, "hooks ("+strings.Join(names, ", ")+")")
		}
	}

	// git-lfs runs what these name, so LFS is only trusted without them.
	lfsTrusted := !slices.ContainsFunc(entries, func(e configEntry) bool {
		return e.fromRepo() && (strings.HasPrefix(e.key, "lfs.extension.") ||
			strings.HasPrefix(e.key, "lfs.customtransfer.") || e.key == "lfs.standalonetransferagent")
	})

	var uploadPack, receivePack, credentials bool
	writesIndex := sub == "add" || sub == "commit" || sub == "stash"
	for _, e := range entries {
		if !e.fromRepo() {
			continue
		}
		section, name, leaf := subsectionKey(e.key)
		drop := func() {
			if !slices.Contains(skipped, e.key) {
				skipped = append(skipped, e.key)
			}
		}
		switch {
		case section == "protocol" && leaf == "allow":
			if name == "" {
				override("protocol.ext.allow", outside("protocol.ext.allow", "never"))
				override(e.key, outside(e.key, "user"))
				continue
			}
			fallback, known := protocolDefaults[name]
			if !known {
				fallback = "user"
			}
			override(e.key, outside(e.key, fallback))
		case e.key == "gc.recentobjectshook":
			// It takes a list, so it cannot be replaced: no automatic gc.
			override("gc.auto", "0")
			override("maintenance.auto", "false")
			drop()
		case e.key == "core.alternaterefscommand":
			override(e.key, outside(e.key, "true"))
			drop()
		case section == "includeif":
			// A new worktree can read other config than this one does.
			if sub == "worktree" && len(rest) > 0 && rest[0] == "add" {
				unswitchable = append(unswitchable, e.key)
			}
		case section == "filter" && (leaf == "clean" || leaf == "smudge" || leaf == "process"):
			if e.value == "" || allowedFilter(name, leaf, e.value) && (name != "lfs" || lfsTrusted) {
				continue
			}
			override(e.key, outside(e.key, ""))
			// Adding a file without the filter that should rewrite it would
			// commit what the filter keeps out, so that fails instead.
			if writesIndex {
				override("filter."+name+".required", "true")
			} else {
				override("filter."+name+".required", "false")
			}
			drop()
		case section == "merge" && leaf == "driver":
			// An empty driver would keep "ours" silently; git's own text
			// merge is what runs without a driver.
			override(e.key, outside(e.key, "git merge-file --marker-size=%L %A %O %B"))
			drop()
		case section == "hook" && leaf == "command":
			override("hook."+name+".enabled", "false")
			drop()
		case e.key == "core.sshcommand":
			if !allowedSSHCommand(e.value) {
				override(e.key, outside(e.key, "ssh"))
				drop()
			}
		case e.key == "core.askpass":
			override(e.key, outside(e.key, ""))
			drop()
		case e.key == "core.editor" || e.key == "sequence.editor":
			override(e.key, outside(e.key, "true"))
		case e.key == "core.gitproxy":
			// The first value wins here, so it cannot be overridden.
			override("protocol.git.allow", "never")
			drop()
		case e.key == "gpg.program":
			override(e.key, outside(e.key, "gpg"))
			drop()
		case section == "gpg" && leaf == "program":
			override(e.key, outside(e.key, map[string]string{"ssh": "ssh-keygen", "x509": "gpgsm"}[name]))
			drop()
		case e.key == "gpg.ssh.defaultkeycommand":
			override(e.key, outside(e.key, ""))
			drop()
		case section == "credential" && leaf == "helper":
			credentials = credentials || (e.value != "" && !allowedCredentialHelper(e.value))
		case section == "remote" && leaf == "uploadpack":
			uploadPack = true
			drop()
		case section == "remote" && leaf == "receivepack":
			receivePack = true
			drop()
		case section == "remote" && leaf == "vcs":
			override("protocol."+e.value+".allow", "never")
			drop()
		case section == "remote" && leaf == "proxy", section == "http" && leaf == "proxy":
			override(e.key, outside(e.key, ""))
			drop()
		case section == "http" && leaf == "sslverify" && !strings.EqualFold(e.value, "true"):
			override(e.key, outside(e.key, "true"))
			drop()
		}
	}

	// Credential helpers are a list: emptied, then rebuilt from what may be
	// used, in order. Emptying each URL's list too, because git prefers a
	// URL's entries over later general ones.
	if credentials {
		var keys []string
		for _, e := range entries {
			section, _, leaf := subsectionKey(e.key)
			if section == "credential" && leaf == "helper" && !slices.Contains(keys, e.key) {
				keys = append(keys, e.key)
			}
		}
		for _, k := range keys {
			override(k, "")
		}
		for _, e := range entries {
			if !slices.Contains(keys, e.key) || e.caller {
				continue
			}
			switch {
			case !e.fromRepo():
				// An empty value counts: it clears the helpers before it.
				override(e.key, e.value)
			case e.value == "":
			case allowedCredentialHelper(e.value):
				override(e.key, e.value)
			case !slices.Contains(skipped, e.key):
				skipped = append(skipped, e.key)
			}
		}
	}

	// A partial clone fetches from any command, where no flag reaches.
	if (uploadPack || receivePack) && slices.ContainsFunc(entries, func(e configEntry) bool {
		return e.key == "extensions.partialclone" || strings.HasSuffix(e.key, ".promisor")
	}) {
		unswitchable = append(unswitchable, "remote.<name>.uploadpack or receivepack in a partial clone")
	}

	var flags []string
	switch sub {
	case "diff", "log", "show":
		flags = []string{"--no-ext-diff", "--no-textconv"}
	case "push":
		switch {
		case pushesToThisMachine(ctx, dir, env, globals, rest):
			// The receiving repository's own programs would run here.
			flags = []string{"--receive-pack=git -c core.hooksPath=" + os.DevNull +
				" -c receive.denyCurrentBranch=refuse -c receive.autogc=false -c core.alternateRefsCommand=true receive-pack"}
		case receivePack:
			flags = []string{"--receive-pack=git-receive-pack"}
		}
	case "fetch", "pull", "ls-remote":
		if uploadPack {
			flags = []string{"--upload-pack=git-upload-pack"}
		}
	case "remote":
		if uploadPack && len(rest) > 0 && rest[0] == "show" {
			flags, rest = []string{"show", "-n"}, rest[1:]
		}
	}

	full = append(full, set...)
	full = append(full, globals...)
	if sub != "" {
		full = append(full, sub)
		full = append(full, flags...)
		full = append(full, rest...)
	}
	if len(unswitchable) > 0 {
		return full, skipped, fmt.Errorf("the daemon does not run git %s here: the repository's git config sets %s, which it cannot switch off. Remove the setting or run the git command yourself",
			sub, strings.Join(unswitchable, ", "))
	}
	return full, skipped, nil
}

// submoduleEntries are the repository-level settings of the submodules checked
// out under dir.
func submoduleEntries(ctx context.Context, dir string, env, globals []string, depth int) []configEntry {
	run := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append(slices.Clone(globals), args...)...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return string(out)
	}
	var out []configEntry
	top := ""
	for _, line := range strings.Split(run("-c", "core.fsmonitor=false", "ls-files", "--stage", "-z", "--full-name", ":/"), "\x00") {
		meta, path, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") || depth > 8 {
			continue
		}
		if top == "" {
			top = strings.TrimSpace(run("rev-parse", "--show-toplevel"))
		}
		sub := filepath.Join(top, path)
		if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
			continue
		}
		entries, err := readConfig(ctx, sub, env, nil)
		if err != nil {
			continue // git cannot read it there either
		}
		for _, e := range entries {
			if e.fromRepo() {
				out = append(out, e)
			}
		}
		out = append(out, submoduleEntries(ctx, sub, env, nil, depth+1)...)
	}
	return out
}

// pushesToThisMachine reports whether the remote a push names is a path here.
func pushesToThisMachine(ctx context.Context, dir string, env, globals, rest []string) bool {
	remote := "origin"
	for _, a := range rest {
		if !strings.HasPrefix(a, "-") {
			remote = a
			break
		}
	}
	cmd := exec.CommandContext(ctx, "git", append(slices.Clone(globals), "remote", "get-url", "--push", "--all", remote)...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return isLocalURL(remote)
	}
	return slices.ContainsFunc(strings.Split(strings.TrimSpace(string(out)), "\n"), isLocalURL)
}

var schemeOrHost = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*::|[a-zA-Z][a-zA-Z0-9+.-]*://|[^/\\]{2,}:)`)

func isLocalURL(u string) bool {
	return strings.HasPrefix(u, "file://") || !schemeOrHost.MatchString(u)
}

// Env is the environment for a program that runs git itself in dir (gh), so
// that its git calls follow the same rule. What GIT_CONFIG_COUNT already sets
// stays, before the rule's own entries. Git older than 2.31 ignores it.
func Env(ctx context.Context, dir string) ([]string, error) {
	full, skipped, err := ownArgs(ctx, dir, nil, []string{"status"})
	logSkipped(dir, skipped)
	var env []string
	n := 0
	for _, kv := range os.Environ() { //nolint:forbidigo // passes this process environment to a child process; not configuration
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
			continue
		}
		env = append(env, kv)
	}
	for i := 0; i+1 < len(full) && full[i] == "-c"; i += 2 {
		key, value, _ := strings.Cut(full[i+1], "=")
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, value))
		n++
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n)), err
}

// GHCommand is a gh command the daemon runs on its own behalf in dir: the git
// calls gh makes follow the same rule.
func GHCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	env, err := Env(ctx, dir)
	cmd.Env = env
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

// repoHooks are the hooks the repository would run: executable files in its
// hooks directory, or the directory its core.hooksPath names.
func repoHooks(ctx context.Context, dir string, env, globals []string) []string {
	args := append(slices.Clone(globals), "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	files, err := os.ReadDir(strings.TrimSpace(string(out)))
	if err != nil {
		return nil
	}
	var names []string
	for _, f := range files {
		info, err := f.Info()
		if err != nil || f.IsDir() || strings.HasSuffix(f.Name(), ".sample") || info.Mode()&0o111 == 0 {
			continue
		}
		names = append(names, f.Name())
	}
	return names
}

var lfsFilter = regexp.MustCompile(`^git-lfs (clean -- %f|smudge( --skip)? -- %f|filter-process( --skip)?)$`)

// allowedFilter reports whether a repository's filter is one of the standard
// git-lfs or git-crypt commands.
func allowedFilter(name, leaf, value string) bool {
	if name == "lfs" {
		return lfsFilter.MatchString(value) && strings.Fields(value)[1] == map[string]string{"clean": "clean", "smudge": "smudge", "process": "filter-process"}[leaf]
	}
	if name == "git-crypt" || strings.HasPrefix(name, "git-crypt-") {
		rest, ok := cutProgram(value, "git-crypt")
		return ok && regexp.MustCompile(`^`+leaf+`( --key-name=[A-Za-z0-9_-]+)?$`).MatchString(rest)
	}
	return false
}

// cutProgram returns what follows the program name in value, when value starts
// with it by name or by the path the daemon's own PATH finds it at.
func cutProgram(value, name string) (rest string, ok bool) {
	spellings := []string{name, `"` + name + `"`}
	if p, err := exec.LookPath(name); err == nil && filepath.IsAbs(p) {
		spellings = append(spellings, p, `"`+p+`"`, `'`+p+`'`)
	}
	for _, s := range spellings {
		if r, found := strings.CutPrefix(value, s+" "); found {
			return r, true
		}
	}
	return "", false
}

var sshWithKey = regexp.MustCompile(`^ssh( -o IdentitiesOnly=(yes|no))? -i [A-Za-z0-9_./~][A-Za-z0-9_./~-]*( -o IdentitiesOnly=(yes|no))?$`)

// allowedSSHCommand is the deploy-key form and nothing else.
func allowedSSHCommand(v string) bool { return sshWithKey.MatchString(v) }

var builtinHelper = regexp.MustCompile(`^(store|cache( --timeout=[0-9]+)?|libsecret|osxkeychain|manager|manager-core)$`)

func allowedCredentialHelper(v string) bool {
	if builtinHelper.MatchString(v) {
		return true
	}
	command, shell := strings.CutPrefix(v, "!")
	if !shell {
		return false
	}
	rest, ok := cutProgram(command, "gh")
	return ok && rest == "auth git-credential"
}

// historyNeedsLFS includes deleted files and merge resolutions, not just HEAD.
func historyNeedsLFS(ctx context.Context, dir, branch string) (bool, error) {
	// Attribute rules are meaningful only in attributes files, not in README
	// examples or source strings. -m also examines content introduced by merges.
	out, err := Command(ctx, dir, "log", "-m", "--format=%H", "-1", "--no-ext-diff", "--no-textconv",
		"-G", `filter[[:space:]]*=[[:space:]]*lfs`, branch, "--", ".gitattributes", ":(glob)**/.gitattributes").Output()
	if err != nil || len(out) != 0 {
		return len(out) != 0, err
	}
	// Pointers need not have attributes. Enumerate reachable blobs directly so
	// detection does not depend on git log's merge-diff or rename heuristics.
	objects, err := Command(ctx, dir, "rev-list", "--objects", "--no-object-names", branch, "--").Output()
	if err != nil {
		return false, err
	}
	check := Command(ctx, dir, "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	check.Stdin = bytes.NewReader(objects)
	out, err = check.Output()
	if err != nil {
		return false, err
	}
	var smallBlobs bytes.Buffer
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return false, fmt.Errorf("invalid object metadata: %q", line)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return false, err
		}
		// git-lfs accepts pointer files smaller than 1024 bytes.
		if fields[1] == "blob" && size < 1024 {
			fmt.Fprintln(&smallBlobs, fields[0])
		}
	}
	if smallBlobs.Len() == 0 {
		return false, nil
	}
	batch := Command(ctx, dir, "cat-file", "--batch")
	batch.Stdin = &smallBlobs
	out, err = batch.Output()
	if err != nil {
		return false, err
	}
	reader := bufio.NewReader(bytes.NewReader(out))
	for {
		header, err := reader.ReadString('\n')
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[1] != "blob" {
			return false, fmt.Errorf("invalid blob header: %q", header)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 || size >= 1024 {
			return false, fmt.Errorf("invalid pointer size: %q", header)
		}
		content := make([]byte, size+1) // batch adds a newline after each blob
		if _, err := io.ReadFull(reader, content); err != nil {
			return false, err
		}
		if lfsPointer.Match(content[:size]) {
			return true, nil
		}
	}
}

var lfsPointer = regexp.MustCompile(`\Aversion https://git-lfs.github.com/spec/v1\n(?:ext-[0-9]+-[^\n]+\n)*oid sha256:[0-9a-f]{64}\nsize [0-9]+\n?\z`)

// PushLFS uploads the LFS objects a push of branch needs, which the
// repository's pre-push hook does when a person pushes. History with LFS
// attributes or pointers must not be published if uploading is unavailable.
func PushLFS(ctx context.Context, dir, remote, branch string) (string, error) {
	needed, err := historyNeedsLFS(ctx, dir, branch)
	if err != nil {
		return "", fmt.Errorf("checking LFS history: %w", err)
	}
	if !needed {
		return "", nil
	}
	lfs, err := exec.LookPath("git-lfs")
	if err != nil {
		return "", fmt.Errorf("LFS objects were not uploaded: %w. Install git-lfs or run git push yourself", err)
	}
	entries, err := readConfig(ctx, dir, nil, nil)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(entries, func(e configEntry) bool {
		return e.fromRepo() && (strings.HasPrefix(e.key, "lfs.extension.") ||
			strings.HasPrefix(e.key, "lfs.customtransfer.") || e.key == "lfs.standalonetransferagent")
	}) {
		return "", fmt.Errorf("LFS objects were not uploaded, because the repository configures its own LFS transfer or extension programs. Run git push yourself")
	}
	// Invoke the resolved executable, not `git lfs`, which can resolve to a
	// repository alias. Its child git calls must use the same sanitized config.
	env, err := Env(ctx, dir)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, lfs, "push", remote, branch)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// InstallRunner makes this package the process's gitrunner. The daemon and the
// CLI commands that work on a person's repositories call it; a server role
// does not.
func InstallRunner() {
	gitrunner.Install(gitrunner.Runner{Git: CommandEnv, GH: GHCommand})
}
