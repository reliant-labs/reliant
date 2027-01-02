// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// ownMachine is a machine with two projects, a and b, the worktrees of two
// chats, the Go caches and an npm cache. Every file holds its own path.
type ownMachine struct {
	home, cache, mod   string
	a, b, wt           string // a's and b's main checkouts, and the worktree of a the agent works in
	scratch, elsewhere string // the agent's own scratch, and a directory a workflow may name
}

func (m ownMachine) scope(readable ...string) daemonpolicy.FileScope {
	return daemonpolicy.FileScope{Dir: m.wt, ChatID: "chat-1", ThreadID: "agent-1", OwnFiles: true, Readable: readable}
}

func marker(t *testing.T, path string) string {
	t.Helper()
	put(t, path, "MARK "+path)
	return path
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

func newOwnMachine(t *testing.T) ownMachine {
	t.Helper()
	root := canonicalDir(t.TempDir())
	home := filepath.Join(root, "home")
	m := ownMachine{
		home: home, cache: filepath.Join(root, "cache"), mod: filepath.Join(home, "go", "pkg", "mod"),
		a: filepath.Join(home, "projects", "a"), b: filepath.Join(home, "projects", "b"),
		wt:        filepath.Join(home, ".reliant", "worktrees", "a", "chat-1"),
		scratch:   filepath.Join(home, ".reliant", "scratch", "chat-1", "agent-1"),
		elsewhere: filepath.Join(home, "data"),
	}
	for name, value := range map[string]string{
		"HOME": home, "XDG_CACHE_HOME": m.cache, "GOMODCACHE": m.mod, "GOPATH": filepath.Join(home, "go"),
		"GOCACHE": filepath.Join(m.cache, "go-build"), "GOLANGCI_LINT_CACHE": filepath.Join(m.cache, "golangci-lint"),
		"XDG_DATA_HOME": "", "XDG_CONFIG_HOME": "", "XDG_STATE_HOME": "", "npm_config_cache": "", "FORGE_SLOTS_DIR": "",
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
	} {
		t.Setenv(name, value)
	}
	old := managedProjectsDir
	managedProjectsDir = filepath.Join(home, "projects")
	t.Cleanup(func() { managedProjectsDir = old })

	put(t, filepath.Join(home, ".gitconfig"), "[user]\n\tname = Ada\n\temail = ada@example.com\n[alias]\n\tx = MARK-alias\n")
	for _, repo := range []string{m.a, m.b} {
		marker(t, filepath.Join(repo, "main.go"))
		git(t, repo, "init", "-q", "-b", "main")
		git(t, repo, "add", ".")
		git(t, repo, "commit", "-q", "-m", "first")
	}
	git(t, m.a, "worktree", "add", "-q", "-b", "chat-1", m.wt)
	git(t, m.b, "worktree", "add", "-q", "-b", "chat-1", filepath.Join(home, ".reliant", "worktrees", "b", "chat-1"))
	git(t, m.b, "worktree", "add", "-q", "-b", "chat-2", filepath.Join(home, ".reliant", "worktrees", "b", "chat-2"))
	marker(t, filepath.Join(m.wt, "main.go")) // its own path, not the main checkout's
	return m
}

// others is one file in every place of the user's that is not the agent's.
func (m ownMachine) others(t *testing.T) map[string]string {
	t.Helper()
	wts, scratch := filepath.Join(m.home, ".reliant", "worktrees"), filepath.Join(m.home, ".reliant", "scratch")
	return map[string]string{
		"another project's main checkout":        filepath.Join(m.b, "main.go"),
		"its own project's main checkout":        filepath.Join(m.a, "main.go"),
		"another project's worktree, same chat":  marker(t, filepath.Join(wts, "b", "chat-1", "main.go")),
		"another project's worktree, other chat": marker(t, filepath.Join(wts, "b", "chat-2", "main.go")),
		"a git copy in the Go module cache":      marker(t, filepath.Join(m.mod, "cache", "vcs", "abc", "packed")),
		"an unpacked Go module":                  marker(t, filepath.Join(m.mod, "example.com", "private@v1.0.0", "p.go")),
		"the Go build cache":                     marker(t, filepath.Join(m.cache, "go-build", "00", "x-d")),
		"golangci-lint's cache":                  marker(t, filepath.Join(m.cache, "golangci-lint", "x")),
		"another agent's scratch, same chat":     marker(t, filepath.Join(scratch, "chat-1", "agent-2", "n.md")),
		"the chat's scratch":                     marker(t, filepath.Join(scratch, "chat-1", "n.md")),
		"another chat's scratch":                 marker(t, filepath.Join(scratch, "chat-2", "agent-3", "n.md")),
		"another run's directory in the cache":   marker(t, filepath.Join(m.cache, "pr", "run-2", "task.md")),
		"the home":                               marker(t, filepath.Join(m.home, "notes.md")),
		"npm's log of other commands":            marker(t, filepath.Join(m.home, ".npm", "_logs", "x.log")),
	}
}

// run runs script as the agent's command, started in dir.
func (m ownMachine) run(t *testing.T, dir string, writable Writable, env []string, script string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + m.home, "XDG_CACHE_HOME=" + m.cache}, env...) //nolint:forbidigo // the test's own PATH
	if refusal := Wrap(cmd, daemonpolicy.CredentialsNone, writable); refusal != "" {
		return refusal, RefusedExitCode
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		require.IsType(t, &exec.ExitError{}, err)
	}
	return strings.ReplaceAll(string(out), coverageWarning, ""), cmd.ProcessState.ExitCode()
}

func (m ownMachine) own(readable ...string) Writable {
	return Writable{HandOffsOnly: true, Files: &OwnFiles{Readable: readable, Scratch: m.scratch}}
}

func catAll(paths map[string]string) string {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString("cat '" + p + "' 2>/dev/null; echo\n")
	}
	return b.String()
}

func TestOwnFiles_NoneOfTheUsersOtherFiles(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	others := m.others(t)

	control, _ := m.run(t, m.wt, Writable{}, nil, catAll(others))
	out, _ := m.run(t, m.wt, m.own(), nil, catAll(others))
	scope, all := m.scope(), m.scope()
	all.OwnFiles = false
	limited, unlimited := FileRulesFor(t.Context(), &scope), FileRulesFor(t.Context(), &all)
	for name, path := range others {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, control, "MARK "+path, "control: a command without files: own reads it")
			assert.NotContains(t, out, "MARK "+path)

			f, err := unlimited.OpenRead(path)
			require.NoError(t, err, "control: so do its file tools")
			_ = f.Close()
			_, err = limited.OpenRead(path)
			require.ErrorIs(t, err, ErrFileScope)
			assert.Contains(t, err.Error(), "`readable`", "the refusal names what would allow it")
			assert.ErrorIs(t, limited.CheckWrite(path), ErrFileScope)
		})
	}
	_, missing := limited.OpenRead(filepath.Join(m.home, "nothing-there"))
	_, there := limited.OpenRead(others["the home"])
	assert.Equal(t, strings.ReplaceAll(there.Error(), "notes.md", "nothing-there"), missing.Error(),
		"a refusal does not say whether the file exists")
}

func TestOwnFiles_WhatACommandKeeps(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	kept := map[string]string{
		"its checkout":        filepath.Join(m.wt, "main.go"),
		"its scratch":         marker(t, filepath.Join(m.scratch, "n.md")),
		"what is readable":    marker(t, filepath.Join(m.elsewhere, "d.txt")),
		"npm's downloads":     marker(t, filepath.Join(m.home, ".npm", "_cacache", "x")),
		"a writable hand-off": marker(t, filepath.Join(m.cache, "pr", "run-1", "in.md")),
	}
	handOff := filepath.Join(m.cache, "pr", "run-1")
	w := m.own(m.elsewhere)
	w.Paths = []string{handOff}

	out, code := m.run(t, m.wt, w, nil, catAll(kept)+`
echo new > `+m.scratch+`/out && echo new > `+handOff+`/out && echo new > made.txt
echo no > `+m.elsewhere+`/d.txt; echo no > `+m.elsewhere+`/new.txt
git add made.txt && git commit -q -m second && git log --format='%an %s' -1
git config --global alias.x; true`)
	require.Equal(t, 0, code, out)
	scope := m.scope(m.elsewhere)
	scope.WritableCheckouts = []string{handOff}
	rules := FileRulesFor(t.Context(), &scope)
	for name, path := range kept {
		assert.Contains(t, out, "MARK "+path, name)
		assert.NoError(t, rules.CheckRead(path), name)
	}
	assert.Contains(t, out, "Ada second", "git works, as the user")
	assert.NotContains(t, out, "MARK-alias", "and without the rest of the user's config")
	for _, p := range []string{filepath.Join(m.scratch, "out"), filepath.Join(handOff, "out"), filepath.Join(m.wt, "made.txt")} {
		assert.FileExists(t, p, "what it writes in its own files lasts")
		assert.NoError(t, rules.CheckWrite(p))
	}
	assert.NoFileExists(t, filepath.Join(m.elsewhere, "new.txt"), "readable is read-only")
	raw, err := os.ReadFile(kept["what is readable"])
	require.NoError(t, err)
	assert.Contains(t, string(raw), "MARK")
	assert.ErrorIs(t, rules.CheckWrite(kept["what is readable"]), ErrFileScope)
}

func TestOwnFiles_ReadableOutsideRootsRules(t *testing.T) {
	m := newOwnMachine(t)
	outside := filepath.Join(filepath.Dir(m.home), "data")
	file := marker(t, filepath.Join(outside, "input.txt"))
	// An outside-root working directory ordinarily allows file-tool writes.
	dir := filepath.Dir(outside)
	plan := PlanFor(dir, nil, m.own(outside))
	require.False(t, under(outside, plan.View.Roots...))
	assert.Contains(t, plan.ReadOnly, outside)
	for _, k := range plan.View.Keep {
		assert.NotEqual(t, outside, k.Path, "do not restore outside paths over other sandbox masks")
	}
	scope := m.scope()
	scope.Dir = dir
	assert.NoError(t, FileRulesFor(t.Context(), &scope).CheckWrite(file), "control: otherwise writable")
	scope.Readable = []string{outside}
	rules := FileRulesFor(t.Context(), &scope)
	f, err := rules.OpenRead(file)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.ErrorIs(t, rules.CheckWrite(file), ErrFileScope)
	assert.ErrorIs(t, rules.CheckWrite(filepath.Join(outside, "new.txt")), ErrFileScope)
}

func TestOwnFiles_ReadableOutsideRootsSandbox(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	outside := filepath.Join(filepath.Dir(m.home), "data")
	file := marker(t, filepath.Join(outside, "input.txt"))
	dir := filepath.Dir(outside)
	require.False(t, under(outside, PlanFor(dir, nil, m.own(outside)).View.Roots...))
	// Prove the directory is user-writable without the readable declaration.
	out, code := m.run(t, dir, m.own(), nil, "echo control > "+outside+"/control.txt")
	require.Equal(t, 0, code, out)
	require.FileExists(t, filepath.Join(outside, "control.txt"))
	out, code = m.run(t, dir, m.own(outside), nil, `
cat `+file+` || exit 1
if echo changed > `+file+`; then exit 2; fi
if echo new > `+outside+`/new.txt; then exit 3; fi
`)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "MARK "+file)
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "MARK "+file, string(raw))
	assert.NoFileExists(t, filepath.Join(outside, "new.txt"))
}

// What a command rewrites in its checkout opens nothing for the next one.
func TestOwnFiles_ARewrittenCheckoutOpensNoOtherRepository(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	for name, rewrite := range map[string]func(ownMachine) string{
		".git": func(m ownMachine) string {
			return "echo 'gitdir: " + m.b + "/.git/worktrees/chat-2' > .git"
		},
		".git, to the main checkout's": func(m ownMachine) string { return "echo 'gitdir: " + m.b + "/.git' > .git" },
		"commondir": func(m ownMachine) string {
			return "echo " + m.b + "/.git > " + m.a + "/.git/worktrees/chat-1/commondir"
		},
		"a link in place of .git": func(m ownMachine) string { return "rm .git; ln -s " + m.b + "/.git .git" },
		"alternates": func(m ownMachine) string {
			return "echo " + m.b + "/.git/objects > " + m.a + "/.git/objects/info/alternates"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newOwnMachine(t)
			config := filepath.Join(m.b, ".git", "HEAD")
			out, code := m.run(t, m.wt, m.own(), nil, rewrite(m))
			require.Equal(t, 0, code, out)

			out, _ = m.run(t, m.wt, m.own(), nil, "cat main.go; cat "+config+" && echo OPENED; ls "+m.b+"/.git/objects && echo OPENED; true")
			assert.NotContains(t, out, "OPENED")
			scope := m.scope()
			assert.ErrorIs(t, FileRulesFor(t.Context(), &scope).CheckRead(config), ErrFileScope)
		})
	}
}

// A link in a path the workflow named was not made by the workflow, so the
// command is refused rather than shown where it leads.
func TestOwnFiles_ALinkedReadableIsRefused(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	link := filepath.Join(m.scratch, "in")
	_, code := m.run(t, m.wt, m.own(), nil, "ln -s "+m.b+" "+link)
	require.Equal(t, 0, code)
	for _, readable := range []string{link, m.home, filepath.Dir(m.home), "/", m.cache} {
		out, code := m.run(t, m.wt, m.own(readable), nil, "echo RAN")
		assert.Equal(t, RefusedExitCode, code)
		assert.Contains(t, out, "command not run: "+readable+" cannot be one of its files")
		scope := m.scope(readable)
		assert.ErrorIs(t, FileRulesFor(t.Context(), &scope).CheckRead(filepath.Join(m.wt, "main.go")), ErrFileScope, "its file tools are refused too")
	}
}

// A checkout of another repository inside the command's stays empty, but for
// what the workflow names in it, which is read-only there too.
func TestOwnFiles_ACheckoutInsideItsOwn(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	nested := filepath.Join(m.wt, "sub", "other")
	secret, named := marker(t, filepath.Join(nested, "s.txt")), marker(t, filepath.Join(nested, "data", "d.txt"))
	git(t, nested, "init", "-q", "-b", "main")

	out, _ := m.run(t, m.wt, m.own(filepath.Dir(named)), nil, "cat "+secret+" "+named+"; echo no > "+named+"; echo no > "+filepath.Dir(named)+"/new; true")
	assert.NotContains(t, out, "MARK "+secret)
	assert.Contains(t, out, "MARK "+named)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(named), "new"))
	scope := m.scope(filepath.Dir(named))
	rules := FileRulesFor(t.Context(), &scope)
	assert.ErrorIs(t, rules.CheckRead(secret), ErrFileScope)
	assert.NoError(t, rules.CheckRead(named))
	assert.ErrorIs(t, rules.CheckWrite(named), ErrFileScope)
}

func TestNestedCheckouts(t *testing.T) {
	root := canonicalDir(t.TempDir())
	want := []string{"one", ".tools/two", "one/in/three", "node_modules/p/four", "a/b/c/d/e/f/deep"}
	for i, dir := range want {
		want[i] = filepath.Join(root, dir)
		require.NoError(t, os.MkdirAll(filepath.Join(want[i], ".git"), 0o755))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git", "modules", "m", ".git"), 0o755))
	got, err := findNested(root)
	require.NoError(t, err)
	assert.ElementsMatch(t, want, got)
	assert.Equal(t, filepath.Join(root, "one"), got[0], "the shallowest first")
}

// A directory that was not searched to the end may hold another repository's
// checkout, so nothing runs in it and the file tools read nothing.
func TestOwnFiles_ADirectoryNotSearchedToTheEndIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*testing.T, string)
		why     string
	}{
		"too many directories": {func(t *testing.T, _ string) {
			old := maxNestedDirs
			maxNestedDirs = 2
			t.Cleanup(func() { maxNestedDirs = old })
		}, "too many directories"},
		"one it could open for itself": {func(t *testing.T, dir string) {
			if os.Getuid() == 0 {
				t.Skip("root reads every directory")
			}
			closed := filepath.Join(dir, "closed")
			require.NoError(t, os.Mkdir(closed, 0))
			t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
		}, "closed cannot be read"},
	} {
		for _, inCheckout := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				m := newOwnMachine(t)
				dir := m.wt
				if !inCheckout {
					dir = filepath.Join(m.cache, "pr", "run-1")
				}
				file := marker(t, filepath.Join(dir, "x", "y", "f.txt"))
				tc.prepare(t, dir)

				cmd := exec.Command("true")
				cmd.Dir = dir
				refusal := Wrap(cmd, daemonpolicy.CredentialsNone, m.own())
				assert.Contains(t, refusal, dir+" was not searched to the end")
				assert.Contains(t, refusal, tc.why)
				scope := m.scope()
				scope.Dir = dir
				err := FileRulesFor(t.Context(), &scope).CheckRead(file)
				require.ErrorIs(t, err, ErrFileScope)
				assert.Contains(t, err.Error(), tc.why, "the file tools say why too")
			})
		}
	}
}

// The words of a command are a model's: its environment names no directory
// that is then shown to it.
func TestOwnFiles_TheCommandsEnvironmentOpensNothing(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	path := os.Getenv("PATH") //nolint:forbidigo // the test's own PATH
	var env []string
	for _, name := range []string{"GOMODCACHE", "GOCACHE", "GOPATH", "GOROOT", "FORGE_SLOTS_DIR", "npm_config_cache", "PNPM_HOME", "XDG_DATA_HOME", "FORGE_TOOLS_CACHE", "NVM_DIR"} {
		env = append(env, name+"="+m.b)
	}
	out, _ := m.run(t, m.wt, m.own(), append(env, "PATH="+m.b+":"+path), "cat "+filepath.Join(m.b, "main.go")+"; true")
	assert.NotContains(t, out, "MARK")
}

func TestOwnFiles_ACommandAToolStartsIsLimitedToo(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newOwnMachine(t)
	for _, own := range []bool{false, true} {
		scope := m.scope()
		scope.OwnFiles = own
		cmd := exec.Command("bash", "-c", "cat main.go "+filepath.Join(m.b, "main.go"))
		cmd.Dir = m.wt
		require.NoError(t, WrapForFileScope(daemonpolicy.WithFileScope(t.Context(), &scope), cmd))
		out, _ := cmd.CombinedOutput()
		assert.Contains(t, string(out), "MARK "+filepath.Join(m.wt, "main.go"), "its own checkout's file")
		assert.Equal(t, !own, strings.Contains(string(out), "MARK "+filepath.Join(m.b, "main.go")))
	}
}

func TestOwnFiles_RefusedRatherThanRunWithAllFiles(t *testing.T) {
	cmd := exec.Command("true")
	assert.Contains(t, Wrap(cmd, daemonpolicy.CredentialsInherit, Writable{Files: &OwnFiles{}}), "files: own needs credentials: none")
}

// An engine's socket in the user's directories is out of view with them, and is
// kept hidden where a kept directory shows it.
func TestOwnFiles_EngineSockets(t *testing.T) {
	m := newOwnMachine(t)
	socket := filepath.Join(m.elsewhere, "engine.sock")
	t.Setenv("DOCKER_HOST", "unix://"+socket)
	assert.NotContains(t, PlanFor(m.wt, nil, m.own()).Sockets, socket)
	assert.Contains(t, PlanFor(m.wt, nil, m.own(m.elsewhere)).Sockets, socket)
}

func TestView_ShownElsewhere(t *testing.T) {
	mounts := parseMounts(strings.Join([]string{
		"1 0 8:1 / / rw - ext4 d rw",
		"2 1 8:2 /home /home/workspace rw - ext4 d rw",
		"3 1 8:2 / /mnt/disk rw - ext4 d rw",
		"4 1 8:2 /home/projects/p /opt/p rw - ext4 d rw",
		"5 1 8:2 /home/projects/q /home/workspace/projects/q2 rw - ext4 d rw",
		"6 1 8:2 /other /opt/other rw - ext4 d rw",
		"7 1 8:3 /home /opt/another-disk rw - ext4 d rw",
	}, "\n"))
	v := &View{Roots: []string{"/home/workspace"}}
	assert.ElementsMatch(t, []string{"/mnt/disk/home", "/opt/p"}, v.shownElsewhere(mounts))
}
