//go:build !windows

// scripts/ci-gate-checkout.sh is bash over git, flock and perl on a Unix
// host, so the file builds for every OS but Windows rather than skipping there
// at run time.

package ciguard

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// `task ci` runs in a gate checkout at a fixed path, synced to the caller's
// HEAD and stamped with content-derived mtimes, so Go's test cache replays
// every package the branch did not change: from a fresh worktree it replayed
// none (0 of 276, 2026-11-29), because a test result is keyed on absolute
// paths and mtimes. These run scripts/ci-gate-checkout.sh against a fixture
// repository and hold what makes that sound:
//
//   - the checkout is at the same path every run, and is HEAD's committed
//     content, stamped as scripts/ci-normalize-mtimes.sh stamps it;
//   - the caller is only read: its uncommitted edit, refs and worktree list
//     are as they were;
//   - each run starts clean (an untracked leftover is gone) but keeps the
//     pinned tools in .forge/tools;
//   - a per-command GOTMPDIR (Reliant names a new one for every command, and
//     forge's tests read it) becomes the slot's own beside it, the same every
//     run;
//   - a second gate while the first holds slot 0 takes slot 1, not a wait.
//
// The children read copies of the scripts this process wrote, so the short
// tier's cache sees an edit to either.
func TestGateCheckout(t *testing.T) {
	for _, tool := range []string{"git", "perl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH: the gate checkout needs it", tool)
		}
	}
	tmp := t.TempDir()
	caller := filepath.Join(tmp, "caller")
	gates := filepath.Join(tmp, "gates")
	env := append(os.Environ(), "CI_GATE_DIR="+gates, "CI_GATE_SLOTS=2", "GOTMPDIR="+filepath.Join(tmp, "per-command-gotmp"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.MkdirAll(caller, 0o755); err != nil {
		t.Fatal(err)
	}
	run(caller, "git", "init", "-q")
	for _, s := range []string{"ci-gate-checkout.sh", "ci-normalize-mtimes.sh"} {
		write(filepath.Join(caller, "scripts", s), readText(t, filepath.Join("..", "..", "scripts", s)))
	}
	write(filepath.Join(caller, "a.txt"), "base\n")
	run(caller, "git", "add", "-A")
	run(caller, "git", "commit", "-qm", "base")
	base := run(caller, "git", "rev-parse", "HEAD")
	write(filepath.Join(caller, "a.txt"), "head\n")
	run(caller, "git", "commit", "-qam", "head")
	head := run(caller, "git", "rev-parse", "HEAD")
	run(caller, "git", "remote", "add", "origin", "https://github.com/o/fixture.git")
	// The caller has an uncommitted edit: the gate judges the commit.
	write(filepath.Join(caller, "a.txt"), "dirty\n")
	refs := run(caller, "git", "for-each-ref")
	worktrees := run(caller, "git", "worktree", "list", "--porcelain")

	root := run(caller, "git", "rev-list", "--max-parents=0", "HEAD")
	slot0 := filepath.Join(gates, "fixture-"+root[:12], "0")
	blob := run(caller, "git", "rev-parse", "HEAD:a.txt")
	prefix, err := strconv.ParseInt(blob[:7], 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	wantMtime := strconv.FormatInt(946684800+prefix, 10)
	probe := `printf '%s|%s|%s|%s|%s|%s\n' "$PWD" "$CI_GATE_CHECKOUT" "$(git rev-parse HEAD)" "$(cat a.txt)" "$(perl -e 'print((stat "a.txt")[9])')" "$GOTMPDIR"`
	gate := func(dir string, cmd ...string) string {
		t.Helper()
		return run(dir, append([]string{"bash", "scripts/ci-gate-checkout.sh", "HEAD", base, "--"}, cmd...)...)
	}
	lastLine := func(out string) string { return out[strings.LastIndex(out, "\n")+1:] }

	gotmp := func(slot string) string {
		return filepath.Join(tmp, "forge-gate-fixture-"+root[:12]+"-"+slot+".gotmpdir")
	}
	want := fmt.Sprintf("%s|%s|%s|head|%s|%s", slot0, slot0, head, wantMtime, gotmp("0"))
	out := gate(caller, "bash", "-c", probe)
	if got := lastLine(out); got != want {
		t.Fatalf("first gate = %q, want %q\n%s", got, want, out)
	}
	if !strings.Contains(out, "gate checkout: "+slot0+" (slot 0 of 2)") {
		t.Errorf("the gate does not say where it runs:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(caller, "a.txt")); string(b) != "dirty\n" {
		t.Errorf("the caller's uncommitted edit changed: %q", b)
	}
	if got := run(caller, "git", "for-each-ref"); got != refs {
		t.Errorf("the caller's refs changed:\n%s\nwant\n%s", got, refs)
	}
	if got := run(caller, "git", "worktree", "list", "--porcelain"); got != worktrees {
		t.Errorf("the caller's worktree list changed:\n%s", got)
	}
	if got := run(slot0, "git", "rev-parse", "refs/gate/base"); got != base {
		t.Errorf("refs/gate/base = %s, want %s", got, base)
	}
	if got := run(slot0, "git", "remote", "get-url", "origin"); got != "https://github.com/o/fixture.git" {
		t.Errorf("the gate checkout's origin = %q, want the caller's", got)
	}

	// The next gate reuses the path, cleaned, with the pinned tools kept.
	write(filepath.Join(slot0, "leftover.txt"), "x")
	write(filepath.Join(slot0, ".forge", "tools", "bin", "kcl"), "#!/bin/sh\n")
	if got := lastLine(gate(caller, "bash", "-c", probe)); got != want {
		t.Fatalf("second gate = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(slot0, "leftover.txt")); !os.IsNotExist(err) {
		t.Errorf("an untracked leftover survived the sync: %v", err)
	}
	if _, err := os.Stat(filepath.Join(slot0, ".forge", "tools", "bin", "kcl")); err != nil {
		t.Errorf(".forge/tools did not survive the sync: %v", err)
	}

	// A gate started while slot 0 is held (here, from inside it) takes slot 1.
	slot1 := filepath.Join(filepath.Dir(slot0), "1")
	// (Not exec'd: the outer gate's process must live on, holding its lock.)
	nested := gate(caller, "bash", "-c", `bash scripts/ci-gate-checkout.sh HEAD "$1" -- bash -c "$2"; exit $?`, "nested", base, probe)
	if got, want := lastLine(nested), fmt.Sprintf("%s|%s|%s|head|%s|%s", slot1, slot1, head, wantMtime, gotmp("1")); got != want {
		t.Errorf("a gate beside a held slot 0 = %q, want %q\n%s", got, want, nested)
	}
}

// ci-premerge.sh runs itself through the gate checkout unless told to stay in
// place, and splits a small CPU budget into two waves.
func TestPremergeUsesTheGateCheckoutAndWaves(t *testing.T) {
	script := readText(t, premergeScript)
	for _, want := range []string{
		`if [[ -z "${CI_GATE_IN_PLACE:-}" && -z "${CI_GATE_CHECKOUT:-}" ]]; then`,
		`CI_LOG_DIR=$logs exec scripts/ci-gate-checkout.sh "$head" "$base" -- scripts/ci-premerge.sh "$base"`,
		"((gate_cpus >= 8)) || waves=2",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s does not contain %q", premergeScript, want)
		}
	}
}
