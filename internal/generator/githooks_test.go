package generator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Every hook forge writes must be recognisable as forge's: the CLI activates
// .githooks (core.hooksPath) only when IsForgeManagedGitHook accepts the
// pre-commit there. A header edit that broke the match would silently stop
// activating forge's own hooks in every fresh clone.
func TestGenerateGitHooks_AllRecognisedAsForgeManaged(t *testing.T) {
	g := &ProjectGenerator{Name: "demo", Path: t.TempDir()}
	if err := g.generateGitHooks(); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"pre-commit", "pre-push", "commit-msg"} {
		script, err := os.ReadFile(filepath.Join(g.Path, ".githooks", stage))
		if err != nil {
			t.Fatal(err)
		}
		if !IsForgeManagedGitHook(script) {
			t.Errorf(".githooks/%s is not recognised as forge-managed; its first lines:\n%.200s", stage, script)
		}
	}
}

// TestPrePushHook_LintsOnlyWhatThePushChanges runs the generated pre-push hook
// in a real repository, with a fake `forge` on PATH that records its
// arguments. The hook must lint the files the pushed commits touch that still
// exist — not the whole project, which measured 19 minutes on a 22-entity
// project — and must lint nothing when the push changes no file.
func TestPrePushHook_LintsOnlyWhatThePushChanges(t *testing.T) {
	testkit.Slow(t, "runs the hook through git and sh subprocesses")
	repo := t.TempDir()
	bin := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "forge-args")
	if err := os.WriteFile(filepath.Join(bin, "forge"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >>"+argsLog+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("internal/old/old.go", "package old\n")
	write("internal/kept/kept.go", "package kept\n")
	git("add", "-A")
	git("commit", "-qm", "base")
	// What the remote already has: a remote-tracking ref at the base commit.
	git("update-ref", "refs/remotes/origin/main", "HEAD")

	write("internal/handlers/a/a.go", "package a\n")
	write("db/migrations/0002_x.up.sql", "SELECT 1;\n")
	git("rm", "-q", "internal/old/old.go")
	git("add", "-A")
	git("commit", "-qm", "change")
	head := git("rev-parse", "HEAD")

	hookTo := func(remote, stdin string) (string, error) {
		t.Helper()
		_ = os.Remove(argsLog)
		cmd := exec.Command("sh", "-c", PrePushHook, "pre-push", remote, "https://example.com/r.git")
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FORGE_PRE_PUSH_FULL=", "FORGE_BIN=")
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	hook := func(stdin string) (string, error) { return hookTo("origin", stdin) }
	runHook := func(stdin string) string {
		t.Helper()
		if out, err := hook(stdin); err != nil {
			t.Fatalf("pre-push hook: %v\n%s", err, out)
		}
		got, _ := os.ReadFile(argsLog)
		return strings.TrimSpace(string(got))
	}
	// refused asserts the hook rejects the push, saying why, without
	// running forge.
	refused := func(what, stdin, why string) {
		t.Helper()
		out, err := hook(stdin)
		if err == nil || !strings.Contains(out, why) {
			t.Errorf("%s: err=%v, output:\n%s\nwant a refusal containing %q", what, err, out, why)
		}
		if got, _ := os.ReadFile(argsLog); len(got) != 0 {
			t.Errorf("%s ran forge %q, want nothing", what, got)
		}
	}

	zero := strings.Repeat("0", 40)
	got := runHook("refs/heads/main " + head + " refs/heads/main " + zero + "\n")
	want := "lint --quiet --scope db/migrations/0002_x.up.sql --scope internal/handlers/a/a.go"
	if got != want {
		t.Errorf("hook ran forge %q, want %q (only the pushed, still-existing files)", got, want)
	}

	// Deleting a remote branch pushes no commit, so there is nothing to lint.
	if got := runHook("(delete) " + zero + " refs/heads/old " + head + "\n"); got != "" {
		t.Errorf("a ref deletion ran forge %q, want nothing", got)
	}

	// Once the remote has the commits, a re-push changes nothing.
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	if got := runHook("refs/heads/main " + head + " refs/heads/main " + head + "\n"); got != "" {
		t.Errorf("a push of commits the remote already has ran forge %q, want nothing", got)
	}

	// A commit another remote already has is still new to the destination:
	// a contributor's branch fetched from upstream and pushed to origin.
	git("checkout", "-q", "-b", "topic", head)
	write("internal/up/up.go", "package up\n")
	git("add", "-A")
	git("commit", "-qm", "upstream work")
	git("update-ref", "refs/remotes/upstream/topic", "HEAD")
	topic := git("rev-parse", "HEAD")
	got = runHook("refs/heads/topic " + topic + " refs/heads/topic " + zero + "\n")
	if want := "lint --quiet --scope internal/up/up.go"; got != want {
		t.Errorf("a commit only upstream has ran forge %q, want %q", got, want)
	}

	// A merge whose parents the destination already has: its conflict
	// resolution is the only new code, and it must be linted.
	git("checkout", "-q", "-b", "side", head)
	write("internal/side/side.go", "package side\n")
	git("add", "-A")
	git("commit", "-qm", "side")
	git("update-ref", "refs/remotes/origin/side", "HEAD")
	git("checkout", "-q", "-b", "merged", head)
	git("merge", "-q", "--no-ff", "--no-commit", "side")
	write("internal/kept/kept.go", "package kept\n\n// resolved\n")
	git("add", "-A")
	git("commit", "-qm", "merge side")
	merged := git("rev-parse", "HEAD")
	got = runHook("refs/heads/merged " + merged + " refs/heads/merged " + zero + "\n")
	if want := "lint --quiet --scope internal/kept/kept.go --scope internal/side/side.go"; got != want {
		t.Errorf("a new merge ran forge %q, want %q (its resolution edit included)", got, want)
	}

	// An update to a ref the destination has, touching a name git quotes by
	// default (core.quotePath): the path reaches --scope as it is on disk.
	write("internal/café/café.go", "package cafe\n")
	git("add", "-A")
	git("commit", "-qm", "cafe")
	cafe := git("rev-parse", "HEAD")
	got = runHook("refs/heads/merged " + cafe + " refs/heads/merged " + merged + "\n")
	if want := "lint --quiet --scope internal/café/café.go"; got != want {
		t.Errorf("an update ran forge %q, want %q", got, want)
	}

	// An annotated tag on the checked-out commit: git hands the hook the tag
	// object's sha, not the commit's, and the push is still of HEAD. Alone,
	// and beside the branch it tags (git push --follow-tags).
	git("tag", "-a", "-m", "release", "v1.0.0")
	tag := git("rev-parse", "v1.0.0")
	newOnOrigin := "lint --quiet --scope internal/café/café.go --scope internal/kept/kept.go --scope internal/side/side.go"
	if got := runHook("refs/tags/v1.0.0 " + tag + " refs/tags/v1.0.0 " + zero + "\n"); got != newOnOrigin {
		t.Errorf("an annotated tag on HEAD ran forge %q, want %q", got, newOnOrigin)
	}
	got = runHook("refs/heads/merged " + cafe + " refs/heads/merged " + zero + "\n" +
		"refs/tags/v1.0.0 " + tag + " refs/tags/v1.0.0 " + zero + "\n")
	if got != newOnOrigin {
		t.Errorf("a branch and its annotated tag ran forge %q, want %q", got, newOnOrigin)
	}
	// A release tag on a commit the destination already has brings nothing
	// new, so it goes through unlinted though it is not checked out: its
	// commits were gated when they were pushed. It used to be refused, so
	// `git push origin v0.9.0` failed a commit after the release.
	git("tag", "-a", "-m", "old", "v0.9.0", head)
	if got := runHook("refs/tags/v0.9.0 " + git("rev-parse", "v0.9.0") + " refs/tags/v0.9.0 " + zero + "\n"); got != "" {
		t.Errorf("a tag on a pushed commit ran forge %q, want nothing", got)
	}
	// So does a lightweight one, and one beside the checked-out branch.
	git("tag", "v0.9.1", head)
	got = runHook("refs/heads/merged " + cafe + " refs/heads/merged " + zero + "\n" +
		"refs/tags/v0.9.1 " + head + " refs/tags/v0.9.1 " + zero + "\n")
	if got != newOnOrigin {
		t.Errorf("a branch and a tag on a pushed commit ran forge %q, want %q", got, newOnOrigin)
	}
	// An annotated tag on another commit the destination lacks is another
	// commit, and is refused.
	git("tag", "-a", "-m", "side", "v0.9.2", git("rev-parse", "merged~1"))
	refused("an annotated tag on another unpushed commit",
		"refs/tags/v0.9.2 "+git("rev-parse", "v0.9.2")+" refs/tags/v0.9.2 "+zero+"\n", "is not the checked-out commit")
	// A push to a bare URL has no tracking refs to judge by: a tag on a
	// non-checked-out commit is refused as before.
	if out, err := hookTo("https://example.com/r.git", "refs/tags/v0.9.0 "+git("rev-parse", "v0.9.0")+" refs/tags/v0.9.0 "+zero+"\n"); err == nil || !strings.Contains(out, "is not the checked-out commit") {
		t.Errorf("a tag pushed to a bare URL: err=%v, output:\n%s\nwant a refusal", err, out)
	}

	// A path with a newline in it cannot be told apart from two paths once
	// the list is line-separated, so the hook refuses rather than drop it.
	write("internal/nl/a\nb.go", "package nl\n")
	git("add", "-A")
	git("commit", "-qm", "newline")
	refused("a pushed path containing a newline",
		"refs/heads/merged "+git("rev-parse", "HEAD")+" refs/heads/merged "+cafe+"\n", "contains a newline")

	// A ref that is not checked out: the working tree forge lint reads is
	// another commit's, so the hook refuses the push rather than lint it.
	git("checkout", "-q", "main")
	refused("pushing topic with main checked out",
		"refs/heads/topic "+topic+" refs/heads/topic "+zero+"\n", "is not the checked-out commit")
}

// The hook finds the forge to lint with as the Taskfile does — $FORGE_BIN
// first, then the forge the project pins through scripts/forge.sh — then
// forge on PATH, then Reliant's `reliant forge`, and refuses the push, rather
// than let it through unlinted, when it finds none. It used to run a bare
// `forge`, which under Reliant is absent or a stale `go install`.
func TestPrePushHook_FindsForge(t *testing.T) {
	testkit.Slow(t, "runs the hook through git and sh subprocesses")
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "a")
	stdin := "refs/heads/main " + run("rev-parse", "HEAD") + " refs/heads/main " + strings.Repeat("0", 40) + "\n"

	// Each fake records who ran it. Nothing named forge or reliant is
	// reachable besides the fakes: PATH is the fake dir plus a dir linking
	// only the tools the hook itself runs.
	tools := t.TempDir()
	// sed, head, uname and dirname are scripts/forge.sh's.
	for _, name := range []string{"git", "sh", "mktemp", "rm", "tr", "wc", "sort", "sed", "head", "uname", "dirname"} {
		target, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("no %s on PATH", name)
		}
		if err := os.Symlink(target, filepath.Join(tools, name)); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(t.TempDir(), "ran")
	// fakeAs writes dir/name, which records itself as label.
	fakeAs := func(dir, name, label string) {
		t.Helper()
		script := "#!/bin/sh\nprintf '%s %s\\n' " + label + " \"$*\" >>" + log + "\n"
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { //nolint:gosec // a test stub must be executable
			t.Fatal(err)
		}
	}
	fake := func(dir, name string) { fakeAs(dir, name, name) }
	// cache is scripts/forge.sh's cache of pinned forges, empty until a
	// case below fills it.
	cache := t.TempDir()
	hookIn := func(path, forgeBin, stdin string) (string, string, error) {
		t.Helper()
		_ = os.Remove(log)
		// Bounded: a hook whose dispatcher calls itself must fail the test,
		// not hang it.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, sh, "-c", PrePushHook, "pre-push", "origin", "https://example.com/r.git")
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "PATH="+path+string(os.PathListSeparator)+tools, "FORGE_PRE_PUSH_FULL=", "FORGE_BIN="+forgeBin,
			"FORGE_PIN=", "FORGE_PINNED_CACHE="+cache)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		ran, _ := os.ReadFile(log)
		return strings.TrimSpace(string(ran)), string(out), err
	}
	hook := func(path, forgeBin string) (string, string, error) { return hookIn(path, forgeBin, stdin) }
	const lint = "lint --quiet --scope a.go"

	both := t.TempDir()
	fake(both, "forge")
	fake(both, "reliant")
	pinned := filepath.Join(t.TempDir(), "pinned")
	fake(pinned, "forge-pinned")
	if ran, out, err := hook(both, filepath.Join(pinned, "forge-pinned")); err != nil || ran != "forge-pinned "+lint {
		t.Errorf("FORGE_BIN set: ran %q (err=%v), want the FORGE_BIN forge\n%s", ran, err, out)
	}
	if ran, out, err := hook(both, ""); err != nil || ran != "forge "+lint {
		t.Errorf("forge on PATH: ran %q (err=%v), want PATH's forge\n%s", ran, err, out)
	}
	onlyReliant := t.TempDir()
	fake(onlyReliant, "reliant")
	if ran, out, err := hook(onlyReliant, ""); err != nil || ran != "reliant forge "+lint {
		t.Errorf("only reliant on PATH: ran %q (err=%v), want reliant forge\n%s", ran, err, out)
	}
	if ran, out, err := hook(t.TempDir(), ""); err == nil || ran != "" || !strings.Contains(out, "no forge to lint with") {
		t.Errorf("no forge anywhere: ran %q (err=%v), want a refusal naming the fix\n%s", ran, err, out)
	}

	// FORGE_BIN naming the forge on PATH — bare, or with flags — runs that
	// forge once. A dispatcher named forge called itself here, forever.
	if ran, out, err := hook(both, "forge"); err != nil || ran != "forge "+lint {
		t.Errorf("FORGE_BIN=forge: ran %q (err=%v), want exactly one PATH forge lint\n%s", ran, err, out)
	}
	if ran, out, err := hook(both, "forge --verbose"); err != nil || ran != "forge --verbose "+lint {
		t.Errorf("FORGE_BIN='forge --verbose': ran %q (err=%v), want exactly one PATH forge lint with the flag\n%s", ran, err, out)
	}

	// A project with scripts/forge.sh lints with the forge it pins, as the
	// Taskfile's FORGE does, not whichever forge is on PATH: a stale local
	// build there refused forge.yaml's features.runbooks, a key the v1.36.0
	// pin added, before it could hand the lint to the pin, and the push
	// failed (ranger). The real script runs the pin from its cache here.
	// FORGE_BIN still wins, and with no forge on PATH Reliant's, which hands
	// the command to the pin itself, still runs.
	pinnedCases := func() {
		script, err := templates.ProjectTemplates().Get("forge.sh")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "forge.sh"), script, 0o644); err != nil {
			t.Fatal(err)
		}
		pin := func(version string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(repo, "forge.yaml"), []byte("name: demo\nforge_version: "+version+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		pin("v1.36.0")
		fakeAs(filepath.Join(cache, "v1.36.0", runtime.GOOS+"-"+runtime.GOARCH), "forge", "pinned")
		if ran, out, err := hook(both, ""); err != nil || ran != "pinned "+lint {
			t.Errorf("scripts/forge.sh, a stale forge on PATH: ran %q (err=%v), want the pinned forge\n%s", ran, err, out)
		}
		if ran, out, err := hook(t.TempDir(), ""); err != nil || ran != "pinned "+lint {
			t.Errorf("scripts/forge.sh, no forge on PATH: ran %q (err=%v), want the pinned forge\n%s", ran, err, out)
		}
		if ran, out, err := hook(both, filepath.Join(pinned, "forge-pinned")); err != nil || ran != "forge-pinned "+lint {
			t.Errorf("scripts/forge.sh, FORGE_BIN set: ran %q (err=%v), want the FORGE_BIN forge\n%s", ran, err, out)
		}
		if ran, out, err := hook(onlyReliant, ""); err != nil || ran != "reliant forge "+lint {
			t.Errorf("scripts/forge.sh, only reliant on PATH: ran %q (err=%v), want reliant forge\n%s", ran, err, out)
		}
		// A pin no release names: the script runs the forge on PATH.
		pin("dev")
		if ran, out, err := hook(both, ""); err != nil || ran != "forge "+lint {
			t.Errorf("scripts/forge.sh, a dev pin: ran %q (err=%v), want PATH's forge\n%s", ran, err, out)
		}
	}
	// The script is POSIX sh; on Windows the Taskfile runs go run instead.
	if runtime.GOOS != "windows" {
		pinnedCases()
	}

	// A push with nothing to lint needs no forge: a ref deletion, and a
	// tag on a commit the destination already has.
	noForge := t.TempDir()
	zero := strings.Repeat("0", 40)
	if ran, out, err := hookIn(noForge, "", "(delete) "+zero+" refs/heads/old "+run("rev-parse", "HEAD")+"\n"); err != nil || ran != "" {
		t.Errorf("a ref deletion with no forge: ran %q (err=%v), want it let through\n%s", ran, err, out)
	}
	run("update-ref", "refs/remotes/origin/main", "HEAD")
	run("tag", "v1.0.0")
	if ran, out, err := hookIn(noForge, "", "refs/tags/v1.0.0 "+run("rev-parse", "v1.0.0")+" refs/tags/v1.0.0 "+zero+"\n"); err != nil || ran != "" {
		t.Errorf("a tag on a pushed commit with no forge: ran %q (err=%v), want it let through\n%s", ran, err, out)
	}
}

// A project's own hook — what `project new --in-place` keeps — is never
// forge's, even when it mentions forge.
func TestIsForgeManagedGitHook_ProjectHooks(t *testing.T) {
	for name, script := range map[string]string{
		"empty":                  "",
		"no shebang":             "# forge-managed git pre-commit hook\nexit 0\n",
		"project hook":           "#!/bin/bash\n# Pre-commit hook to format staged Go files\nmake fmt\n",
		"mentions forge later":   "#!/bin/sh\n# our hook\n# forge-managed git pre-commit hook\nforge lint\n",
		"shebang only":           "#!/bin/sh",
		"header without shebang": "\n# forge-managed git pre-commit hook\n",
	} {
		if IsForgeManagedGitHook([]byte(script)) {
			t.Errorf("%s: IsForgeManagedGitHook(%q) = true, want false", name, script)
		}
	}
}
