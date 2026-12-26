// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// shellingDaemon is a boundedDaemon that runs real shell calls, with its outbox
// in dir.
func shellingDaemon(t *testing.T, su *fakeSelfUpdate, dir string) *selfUpdatingDaemon {
	t.Helper()
	s := boundedDaemon(t, su)
	exec := toolexec.NewLocalToolExecutor(newDaemonToolsFactory(Host{}))
	exec.SetDaemonClient(daemon.NewLocalClient())
	s.d.localExecutor = exec
	s.d.bootCfg.DataDir = dir
	s.d.takeCalls()
	s.d.restoreResultOutbox()
	return s
}

// moveWithAHungJournal is an auto-updating daemon with a shell call, req-1, that
// the user has just moved to the background, and whose journal write does not
// return until letGo.
func moveWithAHungJournal(t *testing.T, su *fakeSelfUpdate) (s *selfUpdatingDaemon, letGo func()) {
	t.Helper()
	dir, data := t.TempDir(), t.TempDir()
	s = shellingDaemon(t, su, data)
	d := s.d

	mgr := shell.GetBackgroundManager()
	writing, release := make(chan string, 1), make(chan struct{})
	mgr.SetPersistenceCallback(&shell.PersistenceCallback{OnCreate: func(p *shell.BackgroundProcess) error {
		writing <- p.ID
		<-release
		return nil
	}})
	letGo = sync.OnceFunc(func() { close(release) })
	moved := ""
	t.Cleanup(func() {
		letGo()
		testkit.Eventually(t, "every call has ended", func() bool { return len(d.calls.all()) == 0 })
		if moved != "" {
			_ = mgr.KillProcess(moved)
		}
		mgr.SetPersistenceCallback(nil)
	})

	s.start(t)
	waitForUpgradeState(t, d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	command, started, _ := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	d.markToolExecutionBackgrounded("req-1", "toolu_req-1")
	moved = testkit.Receive(t, "the journal's write", writing)
	return s, letGo
}

// A journal write that does not return, while a command is moved to the
// background, does not hang an update that is due: the drain gives up at its
// deadline, and the daemon takes new calls again.
func TestAHungJournalDoesNotHangADueUpdate(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s, letGo := moveWithAHungJournal(t, su)
	d := s.d
	first := true
	su.beforeDrain = func() {
		if first {
			first = false
			s.clock.advance(selfOverdueDrain) // the drain's deadline passes
		}
	}
	s.clock.advance(testWithin) // overdue
	testkit.Eventually(t, "the install", func() bool { return su.applies.Load() == 1 })
	testkit.Eventually(t, "the drain's end at its deadline", func() bool {
		return upgradeState(d) == reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED
	})
	require.False(t, d.upgrade.exitRequested(), "nothing was installed over the running call")

	run := d.prepareToolRequest(nil, shellCall(t, "req-2", t.TempDir(), "echo again", false))
	require.NotNil(t, run, "a new call is taken again")
	go run()
	require.Contains(t, heldResponse(t, d, "req-2").GetContent(), "again")
	require.Equal(t, toolexec.ToolRequestRunning, d.results.state("req-1"))

	letGo()
	var out tools.BashBackgroundOutput
	resp := heldResponse(t, d, "req-1")
	require.NoError(t, json.Unmarshal([]byte(resp.GetContent()), &out), resp.GetContent())
	require.True(t, out.Backgrounded)
}

// Nor does it hang the drain and the handoff of a forced update, and the next
// image answers the call as interrupted. The exec between them is not run here:
// it waits for a thread the kernel cannot interrupt.
func TestAHungJournalDoesNotHangAForcedUpdate(t *testing.T) {
	wait := callEndWait
	callEndWait = 200 * time.Millisecond
	t.Cleanup(func() { callEndWait = wait })
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s, _ := moveWithAHungJournal(t, su)
	su.beforeDrain = func() { s.clock.advance(selfQuietDrain) }
	req := restartRequest(selfEpoch).GetRestartRequested()
	req.Urgency = reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY
	s.d.handleRestartRequested(context.Background(), req)
	testkit.Eventually(t, "the forced drain's end at its deadline", s.d.upgrade.exitRequested)

	handed := make(chan []hotswap.Process, 1)
	go func() {
		procs, _ := s.d.HandOff(true) // the exec follows
		handed <- procs
	}()
	require.Empty(t, testkit.Receive(t, "the handoff", handed), "its command is the background manager's to hand over")
	next := carryingDaemon(t, s.d.bootCfg.DataDir)
	require.Equal(t, toolexec.ErrorCodeDaemonRestarted, heldResponse(t, next, "req-1").GetErrorCode())
}
