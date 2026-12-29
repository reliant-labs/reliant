// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// The fork watchdog's self-heal (reliant#1919) stops the largest background
// command, by the size its process group is given, and only that one; a
// package command a person started is never a candidate, however large. The
// stopped command's output says why.
func TestStopLargest_StopsOnlyTheLargestAgentCommand(t *testing.T) {
	m, _ := newReapTestManager(t)
	small := startQuiet(t, m, StartProcessOptions{ChatID: "chat-small"})
	large := startQuiet(t, m, StartProcessOptions{ChatID: "chat-large-1234567890", Command: "exec sleep 301"})
	panel := startQuiet(t, m, StartProcessOptions{PackageCommand: true})

	sizes := map[int]uint64{
		small.GetPID(): 4,
		large.GetPID(): 1800,
		panel.GetPID(): 5000,
	}
	stopped := m.StopLargest(func(pgid int) uint64 { return sizes[pgid] }, "this machine's process table stayed full")

	require.Contains(t, stopped, "`exec sleep 301`")
	require.Contains(t, stopped, "1800 tasks")
	require.Contains(t, stopped, "chat chat-lar")
	require.Equal(t, "killed", large.StatusSafe())
	require.Equal(t, "running", small.StatusSafe())
	require.Equal(t, "running", panel.StatusSafe(), "a package command a person started is never stopped")

	require.Eventually(t, func() bool {
		lines, err := m.GetCombinedOutput(large.ID)
		if err != nil {
			return false
		}
		for _, l := range lines {
			if strings.Contains(l.Text, "[reliant] Stopped this background process: this machine's process table stayed full") {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "the stopped command's output says why")
}

// Nothing sized, nothing stopped.
func TestStopLargest_NothingToStop(t *testing.T) {
	m, _ := newReapTestManager(t)
	p := startQuiet(t, m, StartProcessOptions{ChatID: "c"})
	require.Empty(t, m.StopLargest(func(int) uint64 { return 0 }, "why"))
	require.Empty(t, m.StopLargest(nil, "why"))
	require.Equal(t, "running", p.StatusSafe())
}

// A command that SIGKILL did not end stays running, and the largest. The next
// heal stops another one.
func TestStopLargest_GoesOnPastOneThatSurvivedItsKill(t *testing.T) {
	m, stuck := adoptCommandIgnoringSIGTERM(t)
	other := startQuiet(t, m, StartProcessOptions{ChatID: "c", Command: "exec sleep 301"})
	sizes := func(pgid int) uint64 { return map[int]uint64{stuck.GetPID(): 1800, other.GetPID(): 4}[pgid] }
	end := surviveSIGKILL(t)
	require.Empty(t, m.StopLargest(sizes, "why"), "it stopped nothing, and says so")
	require.Equal(t, "running", stuck.StatusSafe())
	end()

	require.Contains(t, m.StopLargest(sizes, "why"), "`exec sleep 301`")
	require.Equal(t, "killed", other.StatusSafe())
}

// Someone else's stop of the largest command is still in its normal time when
// the heal runs: the heal joins it, and ends no second command in its place.
func TestStopLargest_JoinsAStopInProgress(t *testing.T) {
	kill := forceKill
	reached, goOn := make(chan struct{}, 2), make(chan struct{})
	forceKill = func(pgid int) error { reached <- struct{}{}; <-goOn; return kill(pgid) }
	t.Cleanup(func() { forceKill = kill })
	m, large := adoptCommandIgnoringSIGTERM(t)
	other := startQuiet(t, m, StartProcessOptions{ChatID: "c", Command: "exec sleep 301"})
	sizes := func(pgid int) uint64 { return map[int]uint64{large.GetPID(): 1800, other.GetPID(): 4}[pgid] }

	killed, healed := make(chan error, 1), make(chan string, 1)
	go func() { killed <- m.KillProcess(large.ID) }()
	testkit.Receive(t, "the first stop to reach its SIGKILL", reached)
	go func() { healed <- m.StopLargest(sizes, "why") }()
	select {
	case <-reached: // the heal chose the same command
	case stopped := <-healed:
		t.Errorf("the heal passed over the command being stopped and ended %s", stopped)
	}
	close(goOn)

	require.NoError(t, testkit.Receive(t, "the first stop", killed))
	if !t.Failed() {
		require.Contains(t, testkit.Receive(t, "the heal", healed), "`stuck`")
	}
	require.Equal(t, "killed", large.StatusSafe())
	require.Equal(t, "running", other.StatusSafe())
}
