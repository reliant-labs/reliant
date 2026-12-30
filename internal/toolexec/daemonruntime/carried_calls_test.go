// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/credsandbox/credsandboxtest"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// carryingDaemon is an auto-updating daemon that runs real shell calls, with
// its outbox in dir. Two of them in one process stand in for two images of it.
func carryingDaemon(t *testing.T, dir string) *daemonClient {
	t.Helper()
	d := startingDaemon(t, dir)
	d.resumeCalls()
	return d
}

// startingDaemon is a carryingDaemon whose start is paused after it took the
// previous image's calls and before it goes on with them.
func startingDaemon(t *testing.T, dir string) *daemonClient {
	t.Helper()
	return shellDaemon(t, dir, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.27.0"})
}

func shellDaemon(t *testing.T, dir string, su *fakeSelfUpdate) *daemonClient {
	t.Helper()
	d := newSelfUpdatingDaemon(t, su).d
	tools.GetToolRegistry() // its first use in a process takes up to 24 s with -race on a busy machine: not in a test's wait
	exec := toolexec.NewLocalToolExecutor(newDaemonToolsFactory(Host{}))
	exec.SetDaemonClient(daemon.NewLocalClient())
	d.localExecutor = exec
	d.bootCfg.DataDir = dir
	d.takeCalls()
	d.restoreResultOutbox()
	return d
}

func shellCall(t *testing.T, id, workDir, command string, runStep bool) *reliantv1.ToolRequest {
	t.Helper()
	input, err := json.Marshal(map[string]any{"command": command, "timeout": 300_000})
	require.NoError(t, err)
	context, err := json.Marshal(map[string]any{"chat_id": "chat-1", "project": map[string]any{"id": "p", "path": workDir}, toolexec.RunStepContextKey: runStep})
	require.NoError(t, err)
	return &reliantv1.ToolRequest{RequestId: id, ToolCallId: "toolu_" + id, ToolName: tools.ShellToolName,
		ToolInput: string(input), ContextJson: string(context), TimeoutMs: 310_000}
}

// startCall runs req on d and waits until its command runs.
func startCall(t *testing.T, d *daemonClient, req *reliantv1.ToolRequest, started string) {
	t.Helper()
	run := d.prepareToolRequest(nil, req)
	require.NotNil(t, run)
	go run()
	testkit.Eventually(t, "the command runs", func() bool {
		_, err := os.Stat(started)
		return err == nil && d.blockingWork() == 0
	})
	pid := commandPID(t, started)
	t.Cleanup(func() {
		if id, ok := osutil.IdentifyProcess(pid); ok && id.PPID == os.Getpid() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
}

func heldResponse(t *testing.T, d *daemonClient, id string) *reliantv1.ToolResponse {
	t.Helper()
	testkit.Eventually(t, "the result of "+id, func() bool { return d.results.state(id) == toolexec.ToolRequestCompleted })
	held := d.results.matching(func(h *heldResult) bool { return h.requestID == id })
	require.Len(t, held, 1)
	return held[0].msg.GetToolResponse()
}

// gatedCommand is a command that waits for its gate file. It gives up when its
// directory is gone, and after about two minutes: nothing else may end it.
func gatedCommand(dir, name string) (command, started, gate string) {
	started, gate = filepath.Join(dir, name+".started"), filepath.Join(dir, name+".gate")
	return fmt.Sprintf(`echo run >> %[1]s.runs; echo $$ > %[1]s.pid; echo before; touch %[1]s; i=0; until [ -e %[2]s ]; do i=$((i+1)); [ -e %[1]s ] && [ $i -lt 6000 ] || exit 9; sleep 0.02; done; echo after; exit 7`, started, gate), started, gate
}

func commandPID(t *testing.T, started string) int {
	t.Helper()
	raw, err := os.ReadFile(started + ".pid")
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return pid
}

// A running call holds no update back, is "running" in the next image from its
// first moment, and is answered there, once. A run step's tombstone, which
// refuses a second run, does not refuse this.
func TestCallsCrossToTheNextImage(t *testing.T) {
	for name, runStep := range map[string]bool{"a model's command": false, "a run step": true} {
		t.Run(name, func(t *testing.T) {
			dir, data := t.TempDir(), t.TempDir()
			old := carryingDaemon(t, data)
			command, started, gate := gatedCommand(dir, "call")
			startCall(t, old, shellCall(t, "req-1", dir, command, runStep), started)
			require.Equal(t, 1, old.runningWork())

			procs, _ := old.HandOff(true)
			require.Len(t, procs, 1)
			require.Equal(t, hotswap.KindCall, procs[0].Kind)
			testkit.Eventually(t, "the old image lets go", func() bool { return len(old.calls.all()) == 0 })
			require.Equal(t, toolexec.ToolRequestRunning, old.results.state("req-1"), "the old image must not answer")

			hotswap.Return(procs)
			next := carryingDaemon(t, data)
			require.Equal(t, toolexec.ToolRequestRunning, next.results.state("req-1"))
			require.Empty(t, next.results.matching(func(*heldResult) bool { return true }), "nothing to tell the gateway but that it runs")
			require.Nil(t, next.prepareToolRequest(nil, shellCall(t, "req-1", dir, command, runStep)), "the worker's resend must not start it again")
			require.Zero(t, next.blockingWork(), "it can cross again")

			require.NoError(t, os.WriteFile(gate, nil, 0o600))
			resp := heldResponse(t, next, "req-1")
			var out tools.ShellOutput
			require.NoError(t, json.Unmarshal([]byte(resp.GetContent()), &out), resp.GetContent())
			assert.Equal(t, "before\nafter\n", out.Stdout)
			assert.Equal(t, 7, out.ExitCode)
			runs, err := os.ReadFile(started + ".runs")
			require.NoError(t, err)
			assert.Equal(t, "run\n", string(runs))
		})
	}
}

// The user's cancel names the tool call, and reaches it in the next image.
func TestACancelReachesACallThatCrossed(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	old := carryingDaemon(t, data)
	command, started, _ := gatedCommand(dir, "call")
	startCall(t, old, shellCall(t, "req-1", dir, command, false), started)
	procs, _ := old.HandOff(true)
	hotswap.Return(procs)
	next := carryingDaemon(t, data)
	next.cancelToolExecution("toolu_req-1")
	assert.Equal(t, "CANCELLED", heldResponse(t, next, "req-1").GetErrorCode())
}

// A failed exec: the runtime that starts again in this image goes on with it.
func TestAFailedExecGivesTheCallsBack(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	d := carryingDaemon(t, data)
	command, started, gate := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)

	_, takeBack := d.HandOff(true)
	require.True(t, d.upgrade.refusing(), "a call that arrives during the exec is refused, and sent again")
	takeBack()
	require.False(t, d.upgrade.refusing())
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	assert.Contains(t, heldResponse(t, d, "req-1").GetContent(), "after")
}

// An update that cannot take a command's output along is not made. The runtime
// that starts again goes on with that call, and with the others already handed
// over in the same swap.
func TestAnUpdateThatCannotStoreOutputGivesTheCallsBack(t *testing.T) {
	const printed, limit = 100_000, 20_000 // more than a pipe holds and the limit together
	for name, redirect := range map[string]string{"stdout": "", "stderr": " >&2"} {
		t.Run(name, func(t *testing.T) {
			dir, data := t.TempDir(), t.TempDir()
			old := carryingDaemon(t, data)
			gates, started := map[string]string{}, map[string]string{}
			for _, id := range []string{"short-1", "long", "short-2", "cancelled"} {
				command, begun, gate := gatedCommand(dir, id)
				if id == "long" {
					command = fmt.Sprintf(`{ head -c %d /dev/zero | tr '\0' x; }%s; `, printed, redirect) + command
				}
				req := shellCall(t, id, dir, command, true)
				input := map[string]any{}
				require.NoError(t, json.Unmarshal([]byte(req.GetToolInput()), &input))
				input["max_output"] = 2*printed + 100 // stderr gets half
				raw, err := json.Marshal(input)
				require.NoError(t, err)
				req.ToolInput = string(raw)
				startCall(t, old, req, begun)
				gates[id], started[id] = gate, begun
			}
			old.upgrade.mu.Lock()
			old.upgrade.exited = true // the runtime has stopped for the swap
			old.upgrade.mu.Unlock()

			lift := hotswaptest.LimitStash(t, limit)
			err := hotswap.SwapExec("/nonexistent/reliant", []string{"reliant"}, nil)
			lift()
			require.ErrorIs(t, err, hotswap.ErrNotHandedOver)

			next := carryingDaemon(t, data)
			next.cancelToolExecution("toolu_cancelled")
			require.Equal(t, "CANCELLED", heldResponse(t, next, "cancelled").GetErrorCode())
			for _, id := range []string{"short-1", "long", "short-2"} {
				require.NoError(t, os.WriteFile(gates[id], nil, 0o600))
				want := map[string]string{"stdout": "before\nafter\n", "stderr": ""}
				if id == "long" {
					want[name] = strings.Repeat("x", printed) + want[name]
				}
				got := shellOutput(t, next, id)
				require.True(t, want["stdout"] == got.Stdout, "%s: stdout: %d bytes", id, len(got.Stdout))
				require.True(t, want["stderr"] == got.Stderr, "%s: stderr: %d bytes", id, len(got.Stderr))
				require.Equal(t, 7, got.ExitCode)
				runs, err := os.ReadFile(started[id] + ".runs")
				require.NoError(t, err)
				require.Equal(t, "run\n", string(runs))
			}
		})
	}
}

// A previous binary that takes no calls answers them from their markers:
// interrupted, outcome unknown. Their commands do not run on unwatched.
func TestARevertToABinaryThatTakesNoCallsStopsThem(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	d := carryingDaemon(t, data)
	command, started, _ := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	pid := commandPID(t, started)
	procs, _ := d.HandOff(false)
	require.Empty(t, procs)
	testkit.Eventually(t, "the command is gone", func() bool { return syscall.Kill(pid, 0) != nil })
	assert.Equal(t, toolexec.ErrorCodeDaemonRestarted, heldResponse(t, carryingDaemon(t, data), "req-1").GetErrorCode())
}

// A revert that comes while the new image starts, when it has taken the calls
// but does not run them yet, misses none of their commands. The binary it goes
// back to takes none here, so all of them are stopped, and none runs twice.
func TestARevertWhileTheCallsAreTakenOverMissesNone(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	old := carryingDaemon(t, data)
	started := map[string]string{}
	var pids []int
	for id, runStep := range map[string]bool{"req-1": false, "req-2": true} {
		command, begun, _ := gatedCommand(dir, id)
		startCall(t, old, shellCall(t, id, dir, command, runStep), begun)
		started[id] = begun
		pids = append(pids, commandPID(t, begun))
	}
	procs, _ := old.HandOff(true)
	require.Len(t, procs, 2)
	hotswap.Return(procs)

	next := startingDaemon(t, data)
	reverted := make(chan error, 1)
	go func() { reverted <- hotswap.RevertExec("/nonexistent/reliant", []string{"reliant"}, nil) }()
	for _, pid := range pids {
		testkit.Eventually(t, "the command is gone", func() bool { return syscall.Kill(pid, 0) != nil })
	}

	// The exec failed, so the start goes on and answers for them.
	next.resumeCalls()
	require.ErrorIs(t, testkit.Receive(t, "the failed revert", reverted), os.ErrNotExist)
	for id, begun := range started {
		assert.Equal(t, toolexec.ErrorCodeDaemonRestarted, heldResponse(t, next, id).GetErrorCode())
		runs, err := os.ReadFile(begun + ".runs")
		require.NoError(t, err)
		assert.Equal(t, "run\n", string(runs))
	}
}

// A command whose output so far was not kept is stopped, and its call answered
// as interrupted: a result with a gap in it would be read as data.
func TestACallWithoutItsOutputSoFarIsInterrupted(t *testing.T) {
	for _, name := range []string{"read_stdout", "read_stderr"} {
		t.Run(name, func(t *testing.T) {
			dir, data := t.TempDir(), t.TempDir()
			old := carryingDaemon(t, data)
			command, started, _ := gatedCommand(dir, "call")
			startCall(t, old, shellCall(t, "req-1", dir, command, true), started)
			pid := commandPID(t, started)
			procs, _ := old.HandOff(true)
			require.Len(t, procs, 1)
			require.NotNil(t, procs[0].Files[name])
			require.NoError(t, procs[0].Files[name].Close())
			delete(procs[0].Files, name)
			hotswap.Return(procs)

			// The gate stays shut: only a stopped command is answered.
			resp := heldResponse(t, carryingDaemon(t, data), "req-1")
			assert.Equal(t, toolexec.ErrorCodeDaemonRestarted, resp.GetErrorCode())
			assert.False(t, resp.GetSuccess())
			testkit.Eventually(t, "the command is gone", func() bool { return syscall.Kill(pid, 0) != nil })
		})
	}
}

// A credentials-none command whose sandbox cannot cross (this test binary does
// not keep its main thread for them, as a daemon does) holds an update back. A
// forced one stops it, and if the exec then fails its call is answered.
func TestASandboxedCallThatCannotCrossIsAnswered(t *testing.T) {
	testkit.Slow(t, "starts a command in the credential sandbox")
	credsandboxtest.Require(t)
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	command, started, _ := gatedCommand(dir, "call")
	req := shellCall(t, "req-1", dir, command, true)
	input := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(req.GetToolInput()), &input))
	input["credentials"] = "none"
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	req.ToolInput = string(raw)
	run := d.prepareToolRequest(nil, req)
	require.NotNil(t, run)
	go run()
	testkit.Eventually(t, "the command runs", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	require.Equal(t, 1, d.blockingWork())

	procs, takeBack := d.HandOff(true)
	require.Empty(t, procs)
	takeBack()
	require.Equal(t, toolexec.ErrorCodeDaemonRestarted, heldResponse(t, d, "req-1").GetErrorCode())
}

// What cannot cross still holds the update back: another tool, and any call of
// a daemon that does not update itself.
func TestWhatDoesNotCrossHoldsAnUpdateBack(t *testing.T) {
	d := carryingDaemon(t, t.TempDir())
	for id, tool := range map[string]string{"r-1": tools.ViewToolName, "r-2": "mcp__x__y"} {
		require.Nil(t, d.openCall(nil, &reliantv1.ToolRequest{RequestId: id, ToolName: tool}).carry)
	}
	// Made, but with no command yet that could cross.
	require.False(t, d.openCall(nil, &reliantv1.ToolRequest{RequestId: "r-3", ToolName: tools.ShellToolName}).carry.CanCross())

	plain := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: false}).d
	require.Nil(t, plain.openCall(nil, &reliantv1.ToolRequest{RequestId: "r-4", ToolName: tools.ShellToolName}).carry)
}

// A cancel that arrives before the call's goroutine has run is not lost.
func TestAnEarlyCancelIsNotLost(t *testing.T) {
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	ran := filepath.Join(dir, "ran")
	run := d.prepareToolRequest(nil, shellCall(t, "req-1", dir, "sleep 60; touch "+ran, false))
	d.cancelToolExecution("toolu_req-1")
	start := time.Now()
	run()
	assert.Less(t, time.Since(start), 30*time.Second)
	assert.Equal(t, "CANCELLED", heldResponse(t, d, "req-1").GetErrorCode())
	assert.NoFileExists(t, ran)
}
