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
	"github.com/reliant-labs/reliant/internal/testcgroup"
)

// asWrapperArg makes this test binary limitCPUAsWrapper (TestMain).
const asWrapperArg = "__limit-cpu-as-wrapper"

func init() {
	dispatchHelper = func() {
		if len(os.Args) == 2 && os.Args[1] == asWrapperArg {
			if err := json.NewEncoder(os.Stdout).Encode(limitCPUAsWrapper()); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
}

// wrapperRun is what limitCPUAsWrapper saw.
type wrapperRun struct {
	Before string // the cgroup it started in
	Procs  []string
	Why    string // why there is no cap
	// Ran is the cgroup the command ran in, CPUMax that cgroup's cap, and
	// OwnMax the cpu.max of the cgroup it started in, while the command runs.
	Ran, CPUMax, OwnMax string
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

// limitCPUAsWrapper does what the slot wrapper does around a command, with a
// share of one CPU, in the cgroup it was started in.
func limitCPUAsWrapper() (r wrapperRun) {
	fail := func(err error) wrapperRun { r.Err = err.Error(); return r }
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
	data, _ = os.ReadFile(filepath.Join(dir, "cpu.max"))
	r.OwnMax = strings.TrimSpace(string(data))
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

// commandCgroup makes a cgroup like the daemon's for one command, beside the
// one this process runs in. It skips where that is not possible: outside a
// daemon's command, or without the cpu controller.
func commandCgroup(t *testing.T) string {
	t.Helper()
	parent, err := testcgroup.Parent()
	if err != nil {
		t.Skip(err)
	}
	if ctl, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control")); err != nil || !hasWord(string(ctl), "cpu") {
		t.Skipf("no cpu controller for the cgroups in %s (%v)", parent, err)
	}
	if inherited, capped := inheritedCPUs(cgroupFS, strings.TrimPrefix(parent, cgroupFS+"/")); capped && inherited <= 1 {
		t.Skip("capped at 1 CPU or less already")
	}
	// Not beside the daemon's command cgroups: a daemon that starts removes the
	// empty ones there whose process it cannot see (internal/proctree, sweep),
	// and this one is empty until its command starts. Its sweep enters only
	// cgroups named like a CPU tier, in lowercase.
	own, err := os.MkdirTemp(parent, fmt.Sprintf("HEAVYJOB-TEST-%d-", os.Getpid()))
	if err != nil {
		t.Skipf("cannot make a cgroup: %v", err)
	}
	dir := filepath.Join(own, fmt.Sprintf("%s%d-1", commandCgroupPrefix, os.Getpid()))
	t.Cleanup(func() {
		// Its last process may not be dead to the kernel's count yet.
		testkit.Eventually(t, "the test's cgroup is removed", func() bool {
			for _, name := range subdirs(dir) {
				_ = os.Remove(filepath.Join(dir, name))
			}
			_ = os.Remove(dir)
			err := os.Remove(own)
			return err == nil || errors.Is(err, os.ErrNotExist)
		})
	})
	// The controllers a command cgroup has.
	ctl, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range strings.Fields(string(ctl)) {
		if err := os.WriteFile(filepath.Join(own, "cgroup.subtree_control"), []byte("+"+c), 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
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

// runInSandbox runs limitCPUAsWrapper as a `credentials: none` command whose
// cgroup is dir, as the daemon starts one.
func runInSandbox(t *testing.T, dir string) wrapperRun {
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
	cmd := exec.CommandContext(ctx, "/proc/self/exe", asWrapperArg)
	cmd.Dir = t.TempDir()
	if refusal := credsandbox.Wrap(cmd, daemonpolicy.CredentialsNone, credsandbox.Writable{}); refusal != "" {
		t.Fatal(refusal)
	}
	defer credsandbox.Release(cmd)
	return runWrapper(t, cmd, dir, credsandbox.Start)
}

// runWrapper starts cmd, which runs limitCPUAsWrapper, in the cgroup dir and
// returns what it saw. Whatever it saw, dir is as it was afterwards.
func runWrapper(t *testing.T, cmd *exec.Cmd, dir string, start func(*exec.Cmd) error) wrapperRun {
	t.Helper()
	startIn(t, cmd, dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := start(cmd); err != nil {
		t.Fatal(err)
	}
	var r wrapperRun
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s%s", err, &stdout, &stderr)
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatalf("%v: %s%s", err, &stdout, &stderr)
	}
	if r.Err != "" {
		t.Fatalf("in the cgroup: %s\n%+v\n%s", r.Err, r, &stderr)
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
