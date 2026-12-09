// Copyright (c) 2025 Reliant Labs
package version_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestReleaseTagSelectsTheReleaseCommit runs scripts/release-tag.sh --dry-run
// against a local origin, with the release gate stubbed green, and checks which
// commit it would tag and which it refuses. The version bump squash-merges to
// main as a different object than the one on the RC branch, so --rc must tag the
// RC head on what IT carries (version, notes, RC shape), while a plain --commit
// must still contain main's bump.
func TestReleaseTagSelectsTheReleaseCommit(t *testing.T) {
	t.Parallel()
	testkit.Slow(t, "builds git repositories and runs release-tag.sh over them")
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("release-tag.sh reads electron/package.json with node, which is not on PATH")
	}

	// The scripts under test, read in-process (cache-sound) and copied beside a
	// stub release-gate.sh that records the commit it was asked about.
	scripts := t.TempDir()
	for _, name := range []string{"release-tag.sh", "rc-shape.sh", "release-lock.sh"} {
		writeFile(t, filepath.Join(scripts, name), readScript(t, name), 0o755)
	}
	gateLog := filepath.Join(t.TempDir(), "gate.log")
	// With RACE_TAG set, the gate stub also publishes that final tag (at RACE_SHA) on
	// origin: another tagger releasing a newer version while this one checks its gate,
	// after release-tag.sh's first never-backwards check and before it takes the lock.
	writeFile(t, filepath.Join(scripts, "release-gate.sh"),
		"#!/usr/bin/env bash\necho \"$2\" >> \""+gateLog+"\"\n"+
			"[ -z \"${RACE_TAG:-}\" ] || git push -q origin \"$RACE_SHA:refs/tags/$RACE_TAG\"\nexit \"${GATE_EXIT:-0}\"\n", 0o755)

	gitEnv := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	origin := filepath.Join(t.TempDir(), "origin.git")
	dir := t.TempDir()
	run := func(d string, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = d
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := run(dir, "git", args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out
	}
	// commit writes electron/package.json at version (and the stable notes when
	// notes is set), then commits.
	commit := func(version string, notes bool, msg ...string) string {
		t.Helper()
		writeFile(t, filepath.Join(dir, "electron", "package.json"), `{"version": "`+version+`"}`+"\n", 0o644)
		if notes {
			writeFile(t, filepath.Join(dir, "docs", "data", "releases", "v"+version+".yaml"), "version: v"+version+"\n", 0o644)
		}
		git("add", "-A")
		args := []string{"commit", "-q", "--allow-empty"}
		for _, m := range msg {
			args = append(args, "-m", m)
		}
		git(args...)
		return git("rev-parse", "HEAD")
	}
	if out, err := run(".", "git", "init", "-q", "--bare", "-b", "main", origin); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, out)
	}
	git("init", "-q", "-b", "main")
	git("remote", "add", "origin", origin)

	m1 := commit("1.0.0", false, "m1")
	// RC branches, each cut off m1 with the train's pin commit.
	rcBranch := func(name string, fix func()) string {
		t.Helper()
		git("checkout", "-q", "-b", name, m1)
		commit("1.0.0", false, "chore(rc): pin forge", "RC-Set: v1.1.0-rc.1")
		fix()
		head := git("rev-parse", "HEAD")
		git("push", "-q", "origin", "HEAD:refs/heads/"+name)
		git("checkout", "-q", "main")
		return head
	}
	// The set fixed in place: its own bump and notes, a different object than main's.
	rcGood := rcBranch("release/v1.1.0-rc.1", func() { commit("1.1.0", true, "chore: release v1.1.0") })
	rcWrongVersion := rcBranch("release/v1.1.0-rc.2", func() { commit("1.0.5", true, "chore: release v1.0.5") })
	rcNoNotes := rcBranch("release/v1.1.0-rc.3", func() { commit("1.1.0", false, "chore: release v1.1.0") })
	// A set whose pin commit kept main's Go SDK replace (reliant#2824).
	rcSDKReplace := rcBranch("release/v1.1.0-rc.5", func() {
		writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/reliant-labs/reliant\n\nrequire github.com/reliant-labs/reliant/sdk/go v1.0.0\n\nreplace github.com/reliant-labs/reliant/sdk/go => ./sdk/go\n", 0o644)
		commit("1.1.0", true, "chore: release v1.1.0")
	})
	// A side branch (no RC-Set pin commit first off main) that heads an RC branch name.
	git("checkout", "-q", "-b", "side", m1)
	commit("1.0.0", false, "a PR head")
	rcBadShape := commit("1.1.0", true, "chore: release v1.1.0")
	git("push", "-q", "origin", "HEAD:refs/heads/release/v1.1.0-rc.4")
	git("checkout", "-q", "main")

	// main: the bump squash-merged independently, then a later fix.
	bump := commit("1.1.0", true, "chore: release v1.1.0 (#1)")
	later := commit("1.1.0", true, "fix: after the bump (#2)")
	git("push", "-q", "origin", "main")
	if bump == rcGood {
		t.Fatal("fixture: main's bump and the RC head must be different objects")
	}

	tag := func(args ...string) (string, error) {
		_ = os.Remove(gateLog)
		return run(dir, "bash", append([]string{filepath.Join(scripts, "release-tag.sh"), "--dry-run"}, args...)...)
	}

	type tagCase struct {
		name    string
		args    []string
		want    string // the commit it would tag; empty means it must refuse
		wantErr string // a fragment of the refusal
	}
	check := func(version string, cases []tagCase) {
		t.Helper()
		for _, tc := range cases {
			out, err := tag(tc.args...)
			if tc.want == "" {
				if err == nil {
					t.Errorf("%s: release-tag.sh succeeded, want a refusal\n%s", tc.name, out)
				} else if !strings.Contains(out, tc.wantErr) {
					t.Errorf("%s: refusal does not say %q\n%s", tc.name, tc.wantErr, out)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: release-tag.sh failed: %v\n%s", tc.name, err, out)
				continue
			}
			if !strings.Contains(out, "git tag "+version+" "+tc.want) {
				t.Errorf("%s: would not tag %s\n%s", tc.name, tc.want[:9], out)
			}
			gated, _ := os.ReadFile(gateLog)
			if strings.TrimSpace(string(gated)) != tc.want {
				t.Errorf("%s: release gate checked %q, want %s", tc.name, strings.TrimSpace(string(gated)), tc.want)
			}
		}
	}

	check("v1.1.0", []tagCase{
		{"--rc tags the RC head, not main's bump", []string{"--rc", "--commit", rcGood}, rcGood, ""},
		{"--rc refuses a head that does not carry main's version", []string{"--rc", "--commit", rcWrongVersion}, "", "does not carry version 1.1.0"},
		{"--rc refuses a head without the stable notes", []string{"--rc", "--commit", rcNoNotes}, "", "docs/data/releases/v1.1.0.yaml is not present"},
		{"--rc refuses a head that is not main + pin + fixes", []string{"--rc", "--commit", rcBadShape}, "", "is not main + the train's pin commit"},
		{"--rc refuses a head whose go.mod replaces the Go SDK", []string{"--rc", "--commit", rcSDKReplace}, "", "replaces github.com/reliant-labs/reliant/sdk/go"},
		{"no flags tag main's bump", nil, bump, ""},
		{"--commit tags a later main commit containing the bump", []string{"--commit", later}, later, ""},
		{"--commit refuses a main commit without the bump", []string{"--commit", m1}, "", "does not contain the version bump"},
		{"--commit refuses the RC head without --rc", []string{"--commit", rcGood}, "", "does not contain the version bump"},
	})

	// A red (or missing) release-gate record refuses an RC head: the record is the only
	// verdict, and no GitHub Actions run is consulted in its place. A gh on PATH that
	// records every call proves nothing asked Actions.
	ghLog := filepath.Join(t.TempDir(), "gh.log")
	ghBin := t.TempDir()
	writeFile(t, filepath.Join(ghBin, "gh"), "#!/usr/bin/env bash\necho \"$*\" >> \""+ghLog+"\"\necho success\n", 0o755)
	_ = os.Remove(gateLog)
	red := exec.Command("bash", filepath.Join(scripts, "release-tag.sh"), "--dry-run", "--rc", "--commit", rcGood)
	red.Dir = dir
	red.Env = append(append([]string{}, gitEnv...), "GATE_EXIT=1", "PATH="+ghBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := red.CombinedOutput(); err == nil {
		t.Errorf("--rc with a red release-gate record: release-tag.sh succeeded, want a refusal\n%s", out)
	} else if !strings.Contains(string(out), "has no green release-gate record") {
		t.Errorf("--rc with a red release-gate record: refusal does not name the record\n%s", out)
	}
	if calls, _ := os.ReadFile(ghLog); len(calls) > 0 {
		t.Errorf("--rc with a red release-gate record asked gh (GitHub Actions) for a verdict:\n%s", calls)
	}

	// main carrying the Go SDK replace (reliant#2824): a tag of such a commit is a
	// release `go install` refuses, so neither the default nor the --commit path tags
	// one, and --skip-release-gate does not waive it; a later main commit whose go.mod
	// requires the SDK by version is still taggable.
	replaceGoMod := "module github.com/reliant-labs/reliant\n\nrequire github.com/reliant-labs/reliant/sdk/go v1.0.0\n\nreplace github.com/reliant-labs/reliant/sdk/go => ./sdk/go\n"
	writeFile(t, filepath.Join(dir, "go.mod"), replaceGoMod, 0o644)
	bump2 := commit("1.2.0", true, "chore: release v1.2.0 (#3)")
	later2 := commit("1.2.0", true, "fix: after the bump (#4)")
	writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/reliant-labs/reliant\n\nrequire github.com/reliant-labs/reliant/sdk/go v1.0.0\n", 0o644)
	pinned := commit("1.2.0", true, "chore: require the SDK by version (#5)")
	git("push", "-q", "origin", "main")
	check("v1.2.0", []tagCase{
		{"no flags refuse main's bump that replaces the Go SDK", nil, "", "replaces github.com/reliant-labs/reliant/sdk/go"},
		{"--commit refuses a main commit that replaces the Go SDK", []string{"--commit", later2}, "", "replaces github.com/reliant-labs/reliant/sdk/go"},
		{"--skip-release-gate does not waive the SDK replace", []string{"--skip-release-gate", "--commit", bump2}, "", "replaces github.com/reliant-labs/reliant/sdk/go"},
		{"--commit tags a main commit that requires the SDK by version", []string{"--commit", pinned}, pinned, ""},
	})

	// --branch-version (control-plane rc-train, cut.reliant_version: branch): the cut bumps
	// the set's own version on its RC branch, so main still declares the last release
	// (1.2.0, tagged) while the RC head carries 1.3.0 with its notes.
	git("tag", "v1.2.0", pinned)
	git("push", "-q", "origin", "refs/tags/v1.2.0")
	ownBranch := func(name, version string) string {
		t.Helper()
		git("checkout", "-q", "-b", name, pinned)
		commit("1.2.0", false, "chore(rc): pin forge", "RC-Set: v1.9.0-rc.1")
		commit(version, true, "chore: release v"+version, "RC-Release: v"+version)
		head := git("rev-parse", "HEAD")
		git("push", "-q", "origin", "HEAD:refs/heads/"+name)
		git("checkout", "-q", "main")
		return head
	}
	rcOwn := ownBranch("release/v1.3.0-rc.1", "1.3.0")
	rcBelow := ownBranch("release/v1.1.5-rc.1", "1.1.5")
	// The same shape, pushed to no RC branch.
	git("checkout", "-q", "-b", "loose", pinned)
	commit("1.2.0", false, "chore(rc): pin forge", "RC-Set: v1.9.0-rc.2")
	loose := commit("1.3.0", true, "chore: release v1.3.0", "RC-Release: v1.3.0")
	git("checkout", "-q", "main")
	check("v1.3.0", []tagCase{
		{"--branch-version tags the RC head's own version, which main does not declare", []string{"v1.3.0", "--rc", "--commit", rcOwn, "--branch-version"}, rcOwn, ""},
		{"without it, a version main does not carry is refused", []string{"v1.3.0", "--rc", "--commit", rcOwn}, "", "origin/main carries version 1.2.0"},
		{"--branch-version refuses a head that carries another version", []string{"v1.3.0", "--rc", "--commit", rcBelow, "--branch-version"}, "", "does not carry version 1.3.0"},
		{"--branch-version needs --rc", []string{"v1.3.0", "--commit", rcOwn, "--branch-version"}, "", "--branch-version needs --rc"},
		{"--branch-version refuses a head on no RC branch", []string{"v1.3.0", "--rc", "--commit", loose, "--branch-version"}, "", "heads no release/vX.Y.Z-rc.N branch"},
	})
	check("v1.1.5", []tagCase{
		{"--branch-version never tags below the newest release (the update feed never goes backwards)", []string{"v1.1.5", "--rc", "--commit", rcBelow, "--branch-version"}, "", "is not above v1.2.0"},
	})

	// For real (no --dry-run), under the release lock on origin. publish runs release-tag.sh
	// with extra environment and reports whether origin then has the tag.
	publish := func(env []string, args ...string) (string, error) {
		t.Helper()
		_ = os.Remove(gateLog)
		cmd := exec.Command("bash", append([]string{filepath.Join(scripts, "release-tag.sh")}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(append([]string{}, gitEnv...), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	onOrigin := func(tag string) string {
		t.Helper()
		out, _ := run(dir, "git", "ls-remote", "--tags", "origin", "refs/tags/"+tag)
		if f := strings.Fields(out); len(f) > 0 {
			return f[0]
		}
		return ""
	}

	// The race (review B1/B2 on reliant#4194): v1.3.0 passes the first check against v1.2.0,
	// then, while its gate is checked, another tagger publishes v1.4.0. The check under the
	// lock sees it, and the older v1.3.0 is never published.
	out, err := publish([]string{"RACE_TAG=v1.4.0", "RACE_SHA=" + pinned}, "v1.3.0", "--rc", "--commit", rcOwn, "--branch-version")
	if err == nil {
		t.Errorf("a newer final published between the first check and the lock: release-tag.sh succeeded, want a refusal\n%s", out)
	} else if !strings.Contains(out, "is not above v1.4.0, a release published on origin since this run first checked") {
		t.Errorf("the refusal under the lock does not name the newer release\n%s", out)
	}
	if got := onOrigin("v1.4.0"); got != pinned {
		t.Fatalf("fixture: the race did not publish v1.4.0 on origin (got %q)", got)
	}
	if got := onOrigin("v1.3.0"); got != "" {
		t.Errorf("the older v1.3.0 reached origin after v1.4.0 was released: %s", got)
	}
	if out, _ := run(dir, "git", "ls-remote", "origin", "refs/release-lock/release"); out != "" {
		t.Errorf("the refused run left the release lock held on origin: %s", out)
	}

	// Without a race, a version above every final is published, under the lock.
	rcNext := ownBranch("release/v1.5.0-rc.1", "1.5.0")
	if out, err := publish(nil, "v1.5.0", "--rc", "--commit", rcNext, "--branch-version"); err != nil {
		t.Errorf("--branch-version v1.5.0 above v1.4.0: release-tag.sh failed: %v\n%s", err, out)
	}
	if got := onOrigin("v1.5.0"); got != rcNext {
		t.Errorf("v1.5.0 on origin is %q, want the RC head %s", got, rcNext)
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
