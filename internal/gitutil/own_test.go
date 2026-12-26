// Copyright (c) 2026 Reliant Labs

package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ownRepo is a repository with one commit, a home of its own and a marker
// directory the configured programs write to when they run.
type ownRepo struct {
	dir, home, ran string
}

func newOwnRepo(t *testing.T) ownRepo {
	t.Helper()
	root := t.TempDir()
	r := ownRepo{dir: filepath.Join(root, "repo"), home: filepath.Join(root, "home"), ran: filepath.Join(root, "ran")}
	for _, d := range []string{r.dir, r.home, r.ran} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	t.Setenv("HOME", r.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(r.home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(r.home, ".gitconfig"))
	// These fixtures own every config scope. Inherited command-scope values
	// can override the helpers under test or add entries absent from the
	// per-file scope reader. Environment-specific tests set their own below.
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	r.git(t, "init", "-q", "-b", "main")
	r.git(t, "config", "user.name", "a")
	r.git(t, "config", "user.email", "a@example.com")
	r.write(t, "f.txt", "one\n")
	r.git(t, "add", "f.txt")
	r.git(t, "commit", "-qm", "one")
	return r
}

// git runs a command the way a person would.
func (r ownRepo) git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}

func (r ownRepo) write(t *testing.T, name, content string) {
	t.Helper()
	p := filepath.Join(r.dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o755))
}

// mark is a program that records that it ran.
func (r ownRepo) mark(name string) string { return "touch " + filepath.Join(r.ran, name) }

func (r ownRepo) ranNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(r.ran)
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
		require.NoError(t, os.Remove(filepath.Join(r.ran, e.Name())))
	}
	return out
}

func (r ownRepo) daemon(t *testing.T, args ...string) string {
	t.Helper()
	out, err := Command(context.Background(), r.dir, args...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return string(out)
}

func TestCommand_StartsNoProgramTheRepositoryNames(t *testing.T) {
	r := newOwnRepo(t)
	remote := filepath.Join(r.home, "remote.git")
	r.git(t, "init", "-q", "--bare", remote)
	r.git(t, "remote", "add", "origin", remote)

	for _, hook := range []string{"post-checkout", "post-index-change", "pre-push", "reference-transaction", "post-merge"} {
		r.write(t, filepath.Join(".git", "hooks", hook), "#!/bin/sh\n"+r.mark("hook-"+hook)+"\n")
	}
	r.git(t, "config", "core.fsmonitor", r.mark("fsmonitor")+";:")
	r.git(t, "config", "filter.x.clean", r.mark("clean")+"; cat")
	r.git(t, "config", "filter.x.smudge", r.mark("smudge")+"; cat")
	r.git(t, "config", "filter.x.required", "true")
	r.git(t, "config", "diff.x.textconv", r.mark("textconv")+"; cat")
	r.git(t, "config", "diff.external", r.mark("extdiff")+"; true")
	r.git(t, "config", "core.alternateRefsCommand", r.mark("alternates")+"; true")
	r.git(t, "config", "gpg.program", filepath.Join(r.dir, "gpg.sh"))
	r.git(t, "config", "log.showSignature", "true")
	r.write(t, "gpg.sh", "#!/bin/sh\n"+r.mark("gpg")+"\n")
	r.write(t, ".gitattributes", "*.txt filter=x diff=x\n")
	// config.worktree is read like any other repository config.
	r.git(t, "config", "extensions.worktreeConfig", "true")
	r.git(t, "config", "--worktree", "core.hooksPath", filepath.Join(r.dir, ".git", "hooks"))
	r.ranNames(t)

	r.write(t, "f.txt", "two\n")
	r.daemon(t, "status", "--porcelain")
	r.daemon(t, "diff")
	r.daemon(t, "log", "-p", "-n1")
	r.daemon(t, "worktree", "add", "-q", "-b", "other", filepath.Join(r.home, "wt"))
	r.daemon(t, "push", "-q", "origin", "main")
	r.daemon(t, "pull", "-q", "--no-rebase", "origin", "main")

	assert.Empty(t, r.ranNames(t), "programs named by the repository ran in the daemon's own calls")
	skipped := Skipped(context.Background(), r.dir, "push")
	assert.Contains(t, skipped, "filter.x.clean")
	require.NotEmpty(t, skipped)
	assert.Contains(t, SkippedNote(skipped), "pre-push", "the result names the hooks that were not run")
}

// Adding a file without the filter that rewrites it would commit what the
// filter keeps out.
func TestCommand_AddFailsRatherThanSkipAFilter(t *testing.T) {
	r := newOwnRepo(t)
	r.git(t, "config", "filter.x.clean", "cat")
	r.write(t, ".gitattributes", "*.txt filter=x\n")
	r.write(t, "f.txt", "secret\n")

	out, err := Command(context.Background(), r.dir, "add", "f.txt").CombinedOutput()
	require.Error(t, err, "%s", out)
}

func TestCommand_KeepsWhatTheUserConfigured(t *testing.T) {
	r := newOwnRepo(t)
	hooks := filepath.Join(r.home, "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\n"+r.mark("global-hook")+"\n"), 0o755))
	r.git(t, "config", "--global", "core.hooksPath", hooks)
	r.git(t, "config", "--global", "filter.x.smudge", r.mark("global-smudge")+"; cat")
	r.write(t, ".gitattributes", "*.txt filter=x\n")
	r.git(t, "add", ".gitattributes")
	r.git(t, "commit", "-qm", "attributes")
	r.ranNames(t)

	r.daemon(t, "worktree", "add", "-q", "-b", "other", filepath.Join(r.home, "wt"))

	assert.ElementsMatch(t, []string{"global-hook", "global-smudge"}, r.ranNames(t))
}

func TestAllowedRepoValues(t *testing.T) {
	for _, ok := range []string{"ssh -i ~/.ssh/deploy", "ssh -i /k/key -o IdentitiesOnly=yes", "ssh -o IdentitiesOnly=yes -i key"} {
		assert.True(t, allowedSSHCommand(ok), ok)
	}
	for _, no := range []string{
		"ssh", "ssh -i k -o ProxyCommand=x", "ssh -i k; x", "ssh -i $(x)", "ssh -i `x`", "ssh -i k\nx",
		"ssh -i k -F cfg", "/tmp/ssh -i k", "ssh -i 'k x'", "ssh -i -oProxyCommand=x",
	} {
		assert.False(t, allowedSSHCommand(no), no)
	}
	for _, ok := range []string{"store", "cache --timeout=3600", "libsecret", "osxkeychain", "manager"} {
		assert.True(t, allowedCredentialHelper(ok), ok)
	}
	for _, no := range []string{"!x", "/tmp/helper", "store --file=x", "!gh auth git-credential; x", "!/tmp/gh auth git-credential"} {
		assert.False(t, allowedCredentialHelper(no), no)
	}
	assert.True(t, allowedFilter("lfs", "clean", "git-lfs clean -- %f"))
	assert.True(t, allowedFilter("lfs", "process", "git-lfs filter-process --skip"))
	assert.False(t, allowedFilter("lfs", "clean", "git-lfs smudge -- %f"))
	assert.False(t, allowedFilter("lfs", "clean", "git-lfs clean -- %f; x"))
	assert.False(t, allowedFilter("x", "clean", "git-lfs clean -- %f"))
}

func TestCommand_CredentialHelpersOfTheRepositoryAreFiltered(t *testing.T) {
	r := newOwnRepo(t)
	r.git(t, "config", "--global", "credential.helper", "!"+r.mark("global-helper")+";:")
	r.git(t, "config", "credential.helper", "!"+r.mark("repo-helper")+";:")
	r.git(t, "config", "credential.https://example.com.helper", "!"+r.mark("url-helper")+";:")

	cmd := Command(context.Background(), r.dir, "credential", "fill")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=example.com\n\n")
	_, _ = cmd.CombinedOutput() // no helper answers, so git gives up

	assert.Equal(t, []string{"global-helper"}, r.ranNames(t))
}

// A submodule's config is its own; what the daemon looks at inside it follows
// the same rule.
func TestCommand_StartsNoProgramASubmoduleNames(t *testing.T) {
	r := newOwnRepo(t)
	sub := filepath.Join(r.dir, "sub")
	r.git(t, "init", "-q", "-b", "main", sub)
	inner := ownRepo{dir: sub, home: r.home, ran: r.ran}
	inner.git(t, "config", "user.name", "a")
	inner.git(t, "config", "user.email", "a@example.com")
	inner.write(t, "g.txt", "one\n")
	inner.git(t, "add", "g.txt")
	inner.git(t, "commit", "-qm", "one")
	r.git(t, "add", "sub")
	r.git(t, "commit", "-qm", "sub")
	inner.git(t, "config", "core.fsmonitor", r.mark("sub-fsmonitor")+";:")
	inner.git(t, "config", "filter.y.clean", r.mark("sub-clean")+"; cat")
	inner.write(t, ".gitattributes", "*.txt filter=y\n")
	inner.write(t, "g.txt", "two\n")
	r.ranNames(t)

	r.daemon(t, "status", "--porcelain")
	r.daemon(t, "diff")

	assert.Empty(t, r.ranNames(t))
}

// A push to a repository on this machine runs none of that repository's hooks.
func TestCommand_PushToThisMachineRunsNoReceivingHook(t *testing.T) {
	r := newOwnRepo(t)
	remote := filepath.Join(r.home, "remote.git")
	r.git(t, "init", "-q", "--bare", remote)
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "post-receive"), []byte("#!/bin/sh\n"+r.mark("post-receive")+"\n"), 0o755))
	r.git(t, "remote", "add", "origin", remote)

	r.daemon(t, "push", "-q", "origin", "main")

	assert.Empty(t, r.ranNames(t))
}

// gh runs git itself, with the environment Env gives it.
func TestEnv_CarriesTheRuleToAProgramThatRunsGit(t *testing.T) {
	r := newOwnRepo(t)
	r.git(t, "config", "core.fsmonitor", r.mark("fsmonitor")+";:")
	r.ranNames(t)
	env, err := Env(context.Background(), r.dir)
	require.NoError(t, err)
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = r.dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	assert.Empty(t, r.ranNames(t))
}

// A program started under GIT_CONFIG_COUNT keeps those settings.
func TestEnv_KeepsTheConfigTheEnvironmentSets(t *testing.T) {
	r := newOwnRepo(t)
	r.git(t, "config", "core.fsmonitor", r.mark("fsmonitor")+";:")
	r.ranNames(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "alias.fromenv")
	t.Setenv("GIT_CONFIG_VALUE_0", "status --porcelain")

	env, err := Env(context.Background(), r.dir)
	require.NoError(t, err)
	counts := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") {
			counts++
		}
	}
	assert.Equal(t, 1, counts)
	cmd := exec.Command("git", "fromenv")
	cmd.Dir = r.dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	assert.Empty(t, r.ranNames(t))
}

// The helper a caller names in the environment answers, and the empty value
// before it still clears the user's, when the repository names one too.
func TestCommandEnv_KeepsTheEnvironmentsCredentialHelper(t *testing.T) {
	r := newOwnRepo(t)
	const key = "credential.https://example.com.helper"
	r.git(t, "config", "--global", key, "!"+r.mark("global-helper")+";:")
	r.git(t, "config", key, "!"+r.mark("repo-helper")+";:")
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0="+key, "GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1="+key, "GIT_CONFIG_VALUE_1=!"+r.mark("env-helper")+";:")

	cmd := CommandEnv(context.Background(), r.dir, env, "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=example.com\n\n")
	_, _ = cmd.CombinedOutput() // no helper answers, so git gives up

	assert.Equal(t, []string{"env-helper"}, r.ranNames(t))
}

func TestCommandEnv_KeepsTheEnvironmentsHooksPath(t *testing.T) {
	r := newOwnRepo(t)
	hooks := filepath.Join(r.home, "env-hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\n"+r.mark("env-hook")+"\n"), 0o755))
	r.write(t, filepath.Join(".git", "hooks", "post-checkout"), "#!/bin/sh\n"+r.mark("repo-hook")+"\n")
	env := append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0="+hooks)

	out, err := CommandEnv(context.Background(), r.dir, env, "worktree", "add", "-q", "-b", "other", filepath.Join(r.home, "wt")).CombinedOutput()
	require.NoError(t, err, "%s", out)

	assert.Equal(t, []string{"env-hook"}, r.ranNames(t))
}

func TestMarkCallers_TellsTheCommandsOwnFromTheEnvironments(t *testing.T) {
	r := newOwnRepo(t)
	env := append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=x.y", "GIT_CONFIG_VALUE_0=env")
	globals := []string{"-c", "x.y=caller", "--no-optional-locks"}
	entries, err := readConfig(context.Background(), r.dir, env, globals)
	require.NoError(t, err)

	markCallers(entries, globals)

	callers := map[string]bool{}
	for _, e := range entries {
		if e.key == "x.y" {
			callers[e.value] = e.caller
		}
	}
	assert.Equal(t, map[string]bool{"env": false, "caller": true}, callers)
}

// A command that was not started prints nothing, so the reason is the error's.
func TestRunIndexCommand_SaysWhyGitWasNotStarted(t *testing.T) {
	r := newOwnRepo(t)
	r.git(t, "config", "filter.a=b.clean", "cat")

	out, err := RunIndexCommand(context.Background(), r.dir, "add", ".")

	require.Error(t, err)
	assert.Contains(t, string(out), "filter.a=b.clean")
}

func TestReadConfigByScope_ReadsWhatShowScopeWould(t *testing.T) {
	for _, noSystem := range []string{"1", "true", "0", ""} {
		t.Run("GIT_CONFIG_NOSYSTEM="+noSystem, func(t *testing.T) {
			r := newOwnRepo(t)
			r.git(t, "config", "--global", "alias.x", "status")
			// A system file of the test's own: whether the host has one decides nothing.
			system := filepath.Join(r.home, "system")
			r.git(t, "config", "--file", system, "alias.y", "status")
			t.Setenv("GIT_CONFIG_SYSTEM", system)
			t.Setenv("GIT_CONFIG_NOSYSTEM", noSystem)
			want, err := readConfig(context.Background(), r.dir, nil, nil)
			require.NoError(t, err)

			got, err := readConfigByScope(context.Background(), r.dir, nil, nil)

			require.NoError(t, err)
			assert.ElementsMatch(t, want, got)
		})
	}
}
