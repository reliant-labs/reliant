// Copyright (c) 2026 Reliant Labs
//go:build linux

// Outside the package: proctree imports osutil.
package osutil_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// TestApplyGracefulCancel_KillsWhatADescendantGroupForksAfterTheCancel: the
// escalation reaches what a descendant starts after the cancel, however it
// left: here a stray group's leader answers SIGTERM by starting a job in a
// session of its own (setsid, as an embedded postgres does) and exiting at
// once, so the job is reparented to init in a group nothing in custody is in.
// No process table reading proves it the command's; its cgroup does, and the
// escalation kills through it.
func TestApplyGracefulCancel_KillsWhatADescendantGroupForksAfterTheCancel(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("needs setsid on PATH")
	}
	limiter := testLimiter(t)
	dir := t.TempDir()
	ready, childFile := filepath.Join(dir, "ready"), filepath.Join(dir, "child")
	// On SIGTERM the stray leader starts `sleep 300` with setsid and exits,
	// while its group's members at the cancel (itself and its `sleep 0.05`)
	// are gone within a moment.
	script := `setsid bash -c 'trap "setsid sleep 300 & echo \$! > ` + childFile + `; exit 0" TERM; : > ` + ready + `; ` + testcmd.Idle() + `' >/dev/null 2>&1
	echo unreachable`
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.WaitDelay = 60 * time.Second
	tree := limiter.Prepare(cmd, proctree.Owner{})
	if tree.Cgroup() == "" {
		t.Skip("the test limiter made no cgroup for the command")
	}
	stop := osutil.ApplyGracefulCancelIn(cmd, 500*time.Millisecond, tree)
	t.Cleanup(stop)
	if err := tree.Start(ctx, cmd); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(tree.Release)
	osutil.AwaitTrapInstalled(t, ready)

	cancel()
	_ = cmd.Wait()
	stop() // what every caller does once Wait has returned

	child := osutil.AwaitPIDFile(t, childFile, "the stray group's leader never started its job on SIGTERM")
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	osutil.AwaitGone(t, child, "a job started in a session of its own after the cancel outlived the escalation")
	giveUp := time.After(osutil.ConditionTimeout)
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for tree.Populated() {
		select {
		case <-giveUp:
			t.Fatalf("the command's cgroup %s still holds processes %v after the escalation", tree.Cgroup(), osutil.ConditionTimeout)
		case <-poll.C:
		}
	}
}

// testLimiter is a process limiter over a cgroup subtree of the test's own,
// made in the delegated parent of the test's cgroup (as proctree's tests do),
// so the daemon's own command cgroups are never touched. It skips where the
// test's cgroup is not delegated to this user.
func testLimiter(t *testing.T) *proctree.Limiter {
	t.Helper()
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Skip("no /proc/self/cgroup")
	}
	own := ""
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			own = p
		}
	}
	parent := filepath.Dir(own)
	if own == "" || own == "/" || parent == "/" {
		t.Skip("not on cgroup v2, or the test's cgroup has no delegated parent")
	}
	parent = filepath.Join("/sys/fs/cgroup", parent)
	// A delegated parent that does not enable pids yet gets it, as
	// proctree's limiter does; a refusal (the parent holds a process) skips.
	ctl, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control"))
	if err == nil && !strings.Contains(" "+strings.TrimSpace(string(ctl))+" ", " pids ") {
		err = os.WriteFile(filepath.Join(parent, "cgroup.subtree_control"), []byte("+pids"), 0)
	}
	if err != nil {
		t.Skipf("cgroup %s does not enable the pids controller for its children: %v", parent, err)
	}
	root := filepath.Join(parent, "osutil-test-"+strconv.Itoa(os.Getpid())+"-"+strings.ReplaceAll(t.Name(), "/", "_"))
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Skipf("cgroup %s is not delegated to this user: %v", parent, err)
	}
	t.Cleanup(func() { removeCgroups(t, root) })
	if err := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+pids"), 0); err != nil {
		t.Skipf("cannot enable the pids controller under %s: %v", root, err)
	}
	return proctree.New(proctree.Config{CgroupRoot: root})
}

// removeCgroups removes cgroup dir and the cgroups under it, deepest first.
func removeCgroups(t *testing.T, dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			removeCgroups(t, filepath.Join(dir, e.Name()))
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		t.Errorf("removing the test's cgroup %s: %v", dir, err)
	}
}
