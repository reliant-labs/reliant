// Copyright (c) 2026 Reliant Labs
//go:build linux

package heavyjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// inSandboxArg makes this test binary limitCPUInSandbox (TestMain).
const inSandboxArg = "__limit-cpu-in-sandbox"

func init() {
	dispatchHelper = func() {
		if len(os.Args) == 2 && os.Args[1] == inSandboxArg {
			if err := json.NewEncoder(os.Stdout).Encode(limitCPUInSandbox()); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
}

// inSandbox is what limitCPUInSandbox saw.
type inSandbox struct {
	Before string // the cgroup it started in
	Procs  []string
	Why    string // why there is no cap
	// Ran is the cgroup the command ran in, CPUMax that cgroup's cap.
	Ran, CPUMax string
	// Made is what is in the cgroup while the command runs, Left what is
	// there after release.
	Made, Left []string
	After      string // the cgroup it ended in
	Subtree    string // the controllers left enabled for children
	// MoveAll is what moveAll said when asked to empty the cgroup, and Stay
	// what it left there.
	MoveAll string
	Stay    []string
	Err     string
}

// limitCPUInSandbox does what the slot wrapper does around a command, with a
// share of one CPU, in the cgroup it was started in.
func limitCPUInSandbox() (r inSandbox) {
	fail := func(err error) inSandbox { r.Err = err.Error(); return r }
	rel, why := ownCgroup("/proc/self/cgroup")
	if why != "" {
		return fail(errors.New(why))
	}
	r.Before = rel
	dir := filepath.Join(cgroupFS, rel)
	var err error
	if r.Procs, err = cgroupProcs(dir); err != nil {
		return fail(err)
	}

	cpu := limitCPU(1)
	r.Why = cpu.why
	r.Made = subdirs(dir)
	var out bytes.Buffer
	c, err := startCapped(cpu, func() *exec.Cmd {
		c := exec.Command("cat", "/proc/self/cgroup")
		c.Stdout, c.Stderr = &out, os.Stderr
		return c
	})
	if err == nil {
		err = c.Wait()
	}
	if err != nil {
		return fail(err)
	}
	r.Ran = strings.TrimPrefix(strings.TrimSpace(out.String()), "0::/")
	data, _ := os.ReadFile(filepath.Join(cgroupFS, r.Ran, "cpu.max"))
	r.CPUMax = strings.TrimSpace(string(data))
	cpu.release()

	r.After, _ = ownCgroup("/proc/self/cgroup")
	r.Left = subdirs(dir)
	data, _ = os.ReadFile(filepath.Join(dir, "cgroup.subtree_control"))
	r.Subtree = strings.TrimSpace(string(data))

	to := filepath.Join(dir, "to")
	if err := os.Mkdir(to, 0o755); err != nil {
		return fail(err)
	}
	if err := moveAll(dir, to); err != nil {
		r.MoveAll = err.Error()
	}
	r.Stay, _ = cgroupProcs(dir)
	return r
}

// subdirs names the cgroups in dir.
func subdirs(dir string) (names []string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// besideCommand is the cgroup that holds the daemon's command cgroup rel is in,
// or is inside of; for a rel in none, it is rel's parent.
//
// Not rel's parent in every case: another heavy command of the same line may
// have split the command cgroup and moved this process into its caller cgroup.
// The command cgroup then has the cpu controller for its children only until
// that command ends, at any moment.
func besideCommand(rel string) string {
	parent := filepath.Dir(rel)
	for dir := rel; dir != "."; dir = filepath.Dir(dir) {
		if isCommandCgroupName(filepath.Base(dir)) {
			parent = filepath.Dir(dir)
		}
	}
	return parent
}

// commandCgroup makes a cgroup like the daemon's for one command, beside the
// one this process runs in. It skips where that is not possible: outside a
// daemon's command, or without the cpu controller.
func commandCgroup(t *testing.T) string {
	t.Helper()
	rel, why := ownCgroup("/proc/self/cgroup")
	if why != "" {
		t.Skip(why)
	}
	beside := besideCommand(rel)
	parent := filepath.Join(cgroupFS, beside)
	if ctl, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control")); err != nil || !hasWord(string(ctl), "cpu") {
		t.Skipf("no cpu controller for the cgroups in %s (%v)", parent, err)
	}
	if inherited, capped := inheritedCPUs(cgroupFS, beside); capped && inherited <= 1 {
		t.Skip("capped at 1 CPU or less already")
	}
	dir, err := os.MkdirTemp(parent, fmt.Sprintf("%s%d-", commandCgroupPrefix, os.Getpid()))
	if err != nil {
		t.Skipf("cannot make a cgroup: %v", err)
	}
	t.Cleanup(func() {
		// Its last process may not be dead to the kernel's count yet.
		testkit.Eventually(t, "the test's cgroup is removed", func() bool {
			for _, name := range subdirs(dir) {
				_ = os.Remove(filepath.Join(dir, name))
			}
			err := os.Remove(dir)
			return err == nil || errors.Is(err, os.ErrNotExist)
		})
	})
	return dir
}

// The tests' cgroups do not go into a command cgroup, whatever this process was
// moved to inside it.
func TestBesideCommand(t *testing.T) {
	for rel, want := range map[string]string{
		"d/commands/cmd-1-2":                              "d/commands",
		"d/commands/batch/cmd-1-2":                        "d/commands/batch",
		"d/commands/cmd-1-2/heavy-3-caller":               "d/commands",
		"d/commands/cmd-1-2/heavy-3-command":              "d/commands",
		"d/commands/cmd-1-2/heavy-3-command/cmd-4-5/deep": "d/commands",
		"user.slice/session-1.scope":                      "user.slice",
	} {
		if got := besideCommand(rel); got != want {
			t.Errorf("besideCommand(%q) = %q, want %q", rel, got, want)
		}
	}
}

// startIn makes cmd start in the cgroup dir.
func startIn(t *testing.T, cmd *exec.Cmd, dir string) {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD, cmd.SysProcAttr.CgroupFD = true, int(f.Fd())
}

// runInSandbox runs limitCPUInSandbox as a `credentials: none` command whose
// cgroup is dir, as the daemon starts one.
func runInSandbox(t *testing.T, dir string) inSandbox {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := credsandbox.Available(self); err != nil {
		if os.Getenv(credsandbox.RequiredEnv) == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	// Only ends one that hangs.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Wrap uses this test binary as the sandbox init. Execute that image
	// through proc: its original Go build path is hidden by the private /tmp.
	cmd := exec.CommandContext(ctx, "/proc/self/exe", inSandboxArg)
	cmd.Dir = t.TempDir()
	if refusal := credsandbox.Wrap(cmd, daemonpolicy.CredentialsNone, credsandbox.Writable{}); refusal != "" {
		t.Fatal(refusal)
	}
	defer credsandbox.Release(cmd)
	startIn(t, cmd, dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := credsandbox.Start(cmd); err != nil {
		t.Fatal(err)
	}
	var r inSandbox
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s%s", err, &stdout, &stderr)
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatalf("%v: %s%s", err, &stdout, &stderr)
	}
	if r.Err != "" {
		t.Fatalf("in the sandbox: %s\n%+v\n%s", r.Err, r, &stderr)
	}
	if want := strings.TrimPrefix(dir, cgroupFS+"/"); r.Before != want || r.After != want {
		t.Errorf("the wrapper started in %q and ended in %q, want %q", r.Before, r.After, want)
	}
	if len(r.Left) != 0 || r.Subtree != "" {
		t.Errorf("left behind: cgroups %v, controllers %q", r.Left, r.Subtree)
	}
	return r
}

// A command in a sandbox of its own cgroup, as the daemon starts every
// `credentials: none` one, gets its share as a cap.
func TestLimitCPU_InASandbox(t *testing.T) {
	r := runInSandbox(t, commandCgroup(t))
	if r.Why != "" {
		t.Fatalf("no cap: %s\n%+v", r.Why, r)
	}
	if filepath.Dir(r.Ran) != r.Before || !strings.HasSuffix(r.Ran, "-command") {
		t.Errorf("the command ran in %q, want a cgroup made for it in %q", r.Ran, r.Before)
	}
	if r.CPUMax != "100000 100000" {
		t.Errorf("the command's cpu.max %q, want a 1-CPU cap", r.CPUMax)
	}
	if r.MoveAll != "" || len(r.Stay) != 0 {
		t.Errorf("moveAll: %q, left %v, want everything moved", r.MoveAll, r.Stay)
	}
}

// A sandbox started inside another command shares that command's cgroup, with
// processes its wrapper can neither move nor name. No cap is possible there.
// The wrapper sees that before it changes anything, and the command runs.
func TestLimitCPU_InASandboxThatSharesItsCgroup(t *testing.T) {
	dir := commandCgroup(t)
	outside := exec.Command("cat")
	startIn(t, outside, dir)
	stdin, err := outside.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := outside.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = outside.Wait()
	})

	r := runInSandbox(t, dir)
	if !hasWord(strings.Join(r.Procs, " "), outsidePID) {
		t.Fatalf("the sandbox does not see the process outside it as %s: %v", outsidePID, r.Procs)
	}
	if r.Why != errOutsideProcess.Error() {
		t.Errorf("why %q, want %q", r.Why, errOutsideProcess)
	}
	if len(r.Made) != 0 {
		t.Errorf("made %v", r.Made)
	}
	if r.Ran != r.Before {
		t.Errorf("the command ran in %q, want %q", r.Ran, r.Before)
	}
	// With processes of both kinds, those it can move are moved.
	if r.MoveAll != errOutsideProcess.Error() || strings.Join(r.Stay, " ") != outsidePID {
		t.Errorf("moveAll: %q, left %v; want %q and only the outside process", r.MoveAll, r.Stay, errOutsideProcess)
	}
}

// Written to cgroup.procs, 0 would move the wrapper itself.
func TestMoveAll_NeverWritesZero(t *testing.T) {
	root := t.TempDir()
	from, to := fakeCgroup(t, root, "from", ""), fakeCgroup(t, root, "to", "")
	if err := os.WriteFile(filepath.Join(from, "cgroup.procs"), []byte("0\n0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveAll(from, to); !errors.Is(err, errOutsideProcess) {
		t.Errorf("moveAll: %v, want %v", err, errOutsideProcess)
	}
	if got, err := os.ReadFile(filepath.Join(to, "cgroup.procs")); err != nil || len(got) != 0 {
		t.Errorf("wrote %q (%v), want nothing", got, err)
	}
}
