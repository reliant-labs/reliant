// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/procledger"
)

// startFakeInit starts a long-lived process shaped as credsandbox.Apply
// leaves an init (argv [path, HelperArg]) in dir, and reaps it at cleanup.
// It is a script that sleeps: the test binary itself must not be re-executed
// with the helper argument.
func startFakeInit(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	script := filepath.Join(t.TempDir(), "init")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script)
	cmd.Args = []string{script, credsandbox.HelperArg}
	cmd.Dir = dir
	if !credsandbox.IsInit(cmd) {
		t.Fatal("the fake is not shaped as an init")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

// An init started outside a Tree (a terminal's shell, a merge-queue regen) is
// accounted by AccountInit with what it holds, matched to its pid, process
// group and start time, until the forget it returns runs. Without it, the
// undumpable init held every worktree reclaim on the machine while it ran.
func TestAccountInit_RecordsTheInitUntilForgotten(t *testing.T) {
	dir := t.TempDir()
	cmd := startFakeInit(t, dir)
	pid := cmd.Process.Pid

	forget := AccountInit(cmd)
	p, ok := procledger.Lookup(pid)
	if !ok {
		t.Fatal("the init is not in the ledger")
	}
	pgid, start, ok := processIdentity(pid)
	if !ok || p.Pgid != pgid || p.Start != start {
		t.Errorf("ledger identity %d/%d, /proc says %d/%d", p.Pgid, p.Start, pgid, start)
	}
	if !slices.Contains(p.Paths, resolved(t, dir)) {
		t.Errorf("the init's cwd %q is not among what it holds: %q", dir, p.Paths)
	}

	forget()
	if _, ok := procledger.Lookup(pid); ok {
		t.Error("forget left the init in the ledger")
	}
	forget() // idempotent
}

// Any other command, or one not started, is not the daemon's to vouch for.
func TestAccountInit_IgnoresAnythingButAStartedInit(t *testing.T) {
	plain := exec.Command("sleep", "60")
	if err := plain.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Process.Kill(); _ = plain.Wait() })
	AccountInit(plain)()
	if _, ok := procledger.Lookup(plain.Process.Pid); ok {
		t.Error("an ordinary command was accounted")
	}
	AccountInit(sandboxInitCmd(t))() // not started: no pid, nothing to record
	AccountInit(nil)()
}

// After a self-update's exec the new image's ledger is empty while the init
// lives on: Reaccount enters it again from the footprint the old image
// journaled (Tree.Footprint), and Release forgets it. A footprint with a
// relative path is not trusted: the init stays unaccounted, and holds.
func TestReaccount_RestoresAReattachedInit(t *testing.T) {
	dir := t.TempDir()
	cmd := startFakeInit(t, dir)
	pid := cmd.Process.Pid

	prepared := (&Limiter{}).Prepare(sandboxInitCmd(t), Owner{})
	if prepared.Footprint() == nil {
		t.Fatal("a prepared init has a footprint to journal")
	}
	if (&Limiter{}).Prepare(exec.Command("true"), Owner{}).Footprint() != nil {
		t.Error("an ordinary command has no footprint")
	}

	untrusted := (*Limiter)(nil).Reattach(pid, "", Owner{})
	untrusted.Reaccount([]string{dir, "relative/path"})
	if _, ok := procledger.Lookup(pid); ok {
		t.Fatal("a footprint with a relative path was trusted")
	}
	untrusted.Release()

	tree := (*Limiter)(nil).Reattach(pid, "", Owner{})
	want := []string{dir, "/usr/bin/reliant"}
	tree.Reaccount(want)
	p, ok := procledger.Lookup(pid)
	if !ok || !slices.Equal(p.Paths, want) {
		t.Fatalf("ledger entry %+v %v, want paths %q", p, ok, want)
	}
	if got := tree.Footprint(); !slices.Equal(got, want) {
		t.Errorf("the reattached tree journals %q, want %q", got, want)
	}
	tree.Release()
	if _, ok := procledger.Lookup(pid); ok {
		t.Error("Release left the reattached init in the ledger")
	}
}
