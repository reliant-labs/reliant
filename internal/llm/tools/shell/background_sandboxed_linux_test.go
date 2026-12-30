// Copyright (c) 2026 Reliant Labs
//go:build linux

package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/credsandbox/credsandboxtest"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/procledger"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

func init() { runtime.LockOSThread() } // as cmd/reliant's main does

// TestMain lets the credential sandbox's helper run from this test binary, and
// starts sandboxes where the daemon does.
func TestMain(m *testing.M) {
	credsandbox.DispatchForTest()
	hotswap.Main(func() { os.Exit(m.Run()) })
}

// A credentials-none process crosses a self-update like any other, and the
// next image accounts its init again: the init is undumpable, and an
// unaccounted one holds every worktree reclaim on the machine.
func TestBackgroundCredentialsNoneSurvivesSelfUpdate(t *testing.T) {
	testkit.Slow(t, "starts a command in the credential sandbox")
	credsandboxtest.Require(t)
	dir := filepath.Join(t.TempDir(), "journal")
	work := t.TempDir()
	first := survivingManager(t, dir)
	proc, err := first.StartProcess(context.Background(), StartProcessOptions{
		Command:     `echo before; ` + testcmd.Until("[ -e go ]") + `; echo after; exit 7`,
		WorkingDir:  work,
		Credentials: daemonpolicy.CredentialsNone,
	})
	require.NoError(t, err)
	require.True(t, credsandbox.IsInit(proc.cmd), "the command is not sandboxed")
	require.True(t, proc.SurvivesSelfUpdate())
	pid := proc.GetPID()
	accounted, ok := procledger.Lookup(pid)
	require.True(t, ok)

	procs, _ := first.HandOff(true)
	require.Len(t, procs, 1)
	procledger.Forget(pid, accounted.Start) // the exec empties this process's memory
	second := imageWith(t, dir, procs)
	adopted, err := second.GetProcess(proc.ID)
	require.NoError(t, err)
	require.True(t, adopted.SurvivesSelfUpdate(), "it can cross the next update too")
	require.Equal(t, pid, adopted.GetPID())
	again, ok := procledger.Lookup(pid)
	require.True(t, ok, "the next image does not account the init")
	require.Equal(t, accounted, again)

	require.NoError(t, os.WriteFile(filepath.Join(work, "go"), nil, 0o600))
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.Equal(t, 7, *exitCode)
	stdout, _, err := second.GetOutput(proc.ID)
	require.NoError(t, err)
	require.Equal(t, "before\nafter\n", stdout)
}

// A start that never finishes does not hold the handoff back for good. Its
// process is stopped, not left to run where nobody can stop it.
func TestBackgroundStuckStartDoesNotBlockTheHandOff(t *testing.T) {
	old := startGateWait
	startGateWait = 50 * time.Millisecond
	t.Cleanup(func() { startGateWait = old })
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	release := make(chan struct{})
	proc, returned := startBlockedBeforeRegistration(t, m, newFIFO(t, "gate").wait(), release)
	awaitReturn(t, "the handoff", func() error {
		_, takeBack := m.HandOff(true)
		takeBack()
		return nil
	})
	require.False(t, alive(proc.GetPID()))
	close(release)
	require.ErrorIs(t, testkit.Receive(t, "the start to return", returned), ErrStoppedForUpdate)
	status, _ := waitDone(t, proc)
	require.Equal(t, "killed", status)
}
