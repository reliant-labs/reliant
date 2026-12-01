// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// weightedLimiter is cgroupLimiter with the cpu controller enabled for its
// command cgroups and weights set; it skips where the cpu controller is not
// delegated.
func weightedLimiter(t *testing.T, rules ...string) *Limiter {
	t.Helper()
	l := cgroupLimiter(t, 512, 4096)
	if err := enableController(l.root, l.commands, "cpu"); err != nil {
		t.Skip("no cpu controller for command cgroups here: ", err)
	}
	w, errs := ParseCPUWeights(rules)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	l.weights = w
	return l
}

// runIn starts cmd as a tree of l for owner, waits for it and returns its
// stdout and the cpu.weight its cgroup had while it ran ("" when it had no
// cgroup).
func runIn(t *testing.T, l *Limiter, cmd *exec.Cmd, owner Owner) (out, weight string, tree *Tree) {
	t.Helper()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	tree = l.Prepare(cmd, owner)
	if dir := tree.Cgroup(); dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, "cpu.weight"))
		if err != nil {
			t.Fatal(err)
		}
		weight = strings.TrimSpace(string(data))
	}
	if err := tree.Start(context.Background(), cmd); err != nil {
		t.Fatalf("starting %v: %v", cmd.Args, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %v", cmd.Args, err)
	}
	tree.Release()
	return buf.String(), weight, tree
}

// Each command's cgroup gets the weight of the run it belongs to: the
// trigger's rule, else the workflow's, else the kernel's 100.
func TestCommandCgroupGetsItsRunsCPUWeight(t *testing.T) {
	testkit.Slow(t, "starts real processes in cgroups")
	l := weightedLimiter(t, "workflow:pr=600", "trigger:trg-release=800")
	for _, c := range []struct {
		owner Owner
		want  string
	}{
		{Owner{Workflow: "pr"}, "600"},
		{Owner{Workflow: "pr", TriggerID: "trg-release"}, "800"},
		{Owner{Workflow: "agent"}, "100"},
		{Owner{}, "100"},
	} {
		if _, got, _ := runIn(t, l, exec.Command("true"), c.owner); got != c.want {
			t.Errorf("owner %+v: cpu.weight %q, want %q", c.owner, got, c.want)
		}
	}
}

// sandboxLike is a command that enters new namespaces the way credsandbox's
// init does (a user, mount and pid namespace, this user mapped to itself),
// and prints its cgroup.
func sandboxLike() *exec.Cmd {
	cmd := exec.Command("cat", "/proc/self/cgroup")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	return cmd
}

// skipWithoutUserNamespaces skips where this user may not create a user
// namespace at all (a sysctl or an LSM forbids it): then no sandboxed command
// starts, cgroup or not.
func skipWithoutUserNamespaces(t *testing.T) {
	t.Helper()
	if err := sandboxLike().Run(); err != nil {
		t.Skip("no unprivileged user namespaces here: ", err)
	}
}

// A command entering namespaces (credsandbox's: every `credentials: none`
// command) runs in a cgroup of its own like any other, with its run's weight
// (reliant bug 1d53f12a: they ran in the daemon's cgroup, with no limit,
// accounting or weight of their own).
func TestSandboxedCommandGetsACgroupOfItsOwn(t *testing.T) {
	testkit.Slow(t, "starts real processes in new namespaces and cgroups")
	skipWithoutUserNamespaces(t)
	t.Cleanup(func() { cloneIntoCgroupRefused.Store(false) })
	l := weightedLimiter(t, "workflow:pr=600")
	out, weight, tree := runIn(t, l, sandboxLike(), Owner{Workflow: "pr"})
	if tree.Cgroup() == "" {
		t.Fatal("a command entering namespaces got no cgroup")
	}
	if want := strings.TrimPrefix(tree.Cgroup(), cgroupFS) + "\n"; !strings.HasSuffix(out, want) {
		t.Fatalf("the command ran in cgroup %q, want %q", out, want)
	}
	if weight != "600" {
		t.Fatalf("cpu.weight %q, want the run's 600", weight)
	}
}

// A command entering namespaces that the kernel will not start in its cgroup
// starts without one — never not at all — and later such commands are not
// offered one. A cgroup with pids.max 0 stands in for the kernel refusing the
// clone.
func TestSandboxedCommandStartsWithoutTheCgroupTheKernelRefused(t *testing.T) {
	testkit.Slow(t, "starts real processes in new namespaces and cgroups")
	skipWithoutUserNamespaces(t)
	t.Cleanup(func() { cloneIntoCgroupRefused.Store(false) })
	l := weightedLimiter(t)

	cmd := sandboxLike()
	var out bytes.Buffer
	cmd.Stdout = &out
	tree := l.Prepare(cmd, Owner{})
	refused := tree.Cgroup()
	if refused == "" {
		t.Fatal("a command entering namespaces got no cgroup")
	}
	if err := os.WriteFile(filepath.Join(refused, "pids.max"), []byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	if err := tree.Start(context.Background(), cmd); err != nil {
		t.Fatalf("a command whose cgroup refused it did not start without one: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	tree.Release()
	if tree.Cgroup() != "" || strings.Contains(out.String(), refused[len(cgroupFS):]) {
		t.Fatalf("the command ran in cgroup %q (tree's %q), want none", out.String(), tree.Cgroup())
	}
	if _, err := os.Stat(refused); !os.IsNotExist(err) {
		t.Fatalf("the refused cgroup %s was left behind (%v)", refused, err)
	}
	if !cloneIntoCgroupRefused.Load() {
		t.Fatal("the refusal was not remembered")
	}
	if next := l.Prepare(sandboxLike(), Owner{}); next.Cgroup() != "" {
		next.Release()
		t.Fatal("a command entering namespaces was offered a cgroup after the kernel refused one")
	}
	// Commands that enter no namespace still get theirs.
	if _, _, plain := runIn(t, l, exec.Command("true"), Owner{}); plain.Cgroup() == "" {
		t.Fatal("a plain command got no cgroup after a sandboxed one was refused")
	}
}
