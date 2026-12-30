// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/terminal"
	"github.com/reliant-labs/reliant/internal/testcmd"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// The two ways a shell call runs its command: one that can cross an update, and
// os/exec's own.
var shellDaemons = map[string]*fakeSelfUpdate{
	"updates itself":  {auto: true, selfOwned: true, version: "1.27.0"},
	"does not update": {},
}

// set gives *p the value v until the test ends.
func set[T any](t *testing.T, p *T, v T) {
	t.Helper()
	was := *p
	*p = v
	t.Cleanup(func() { *p = was })
}

// noStopLimits takes the clock out of a stop, for a test that is not about it.
func noStopLimits(t *testing.T) {
	t.Helper()
	set(t, &stopMarkersWithin, time.Hour)
	set(t, &stopCommandsWithin, time.Hour)
}

// testProcess is one process of a test's command, which wrote its own pid.
type testProcess struct {
	pid   int
	start uint64
}

func (p testProcess) running() bool {
	id, ok := osutil.IdentifyProcess(p.pid)
	return ok && id.Same(p.start) && !id.Exited
}

// processIn waits for the pid in file.
func processIn(t *testing.T, file string) testProcess {
	t.Helper()
	var p testProcess
	testkit.Eventually(t, filepath.Base(file)+" says its pid", func() bool {
		raw, err := os.ReadFile(file)
		if err != nil || !bytes.HasSuffix(raw, []byte("\n")) {
			return false
		}
		p.pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil
	})
	id, ok := osutil.IdentifyProcess(p.pid)
	require.True(t, ok, "%s runs", filepath.Base(file))
	p.start = id.Start
	t.Cleanup(func() {
		if p.running() {
			_ = syscall.Kill(p.pid, syscall.SIGKILL)
		}
	})
	return p
}

// requireGone is what a stop that returned leaves: nobody left to kill, which
// this process would have had to do, and nothing that runs on without it. A
// process that was just killed may take a moment to go.
func requireGone(t *testing.T, procs ...testProcess) {
	t.Helper()
	require.Zero(t, osutil.CancelsInGrace(), "a command is still to be killed")
	for _, p := range procs {
		testkit.Eventually(t, "the process is gone", func() bool { return !p.running() })
	}
}

// sayPID is shell text that writes the shell's pid to file.
func sayPID(file string) string { return "echo $$ >'" + file + "'; " }

func beginCall(t *testing.T, d *daemonClient, id, dir, command string) {
	t.Helper()
	run := d.prepareToolRequest(nil, shellCall(t, id, dir, command, false))
	require.NotNil(t, run)
	go run()
}

// beginExecRun starts command as an exec.run, over s. done closes once it is
// answered.
func beginExecRun(t *testing.T, d *daemonClient, s *gatewaySession, dir, command string) (done <-chan struct{}) {
	t.Helper()
	payload, err := json.Marshal(daemon.RunCommandRequest{Command: command, WorkingDir: dir, TimeoutMs: 300_000})
	require.NoError(t, err)
	over := make(chan struct{})
	go func() {
		defer close(over)
		d.handleDaemonCommand(s, &reliantv1.DaemonCommandRequest{RequestId: "exec-1", CommandType: "exec.run", Payload: payload})
	}()
	return over
}

func execAnswer(t *testing.T, s *gatewaySession) *reliantv1.DaemonCommandResponse {
	t.Helper()
	return testkit.Receive(t, "exec.run's answer", s.sendCh).GetDaemonCommandResponse()
}

func markerOf(data, id string) string { return filepath.Join(data, outboxDirName, id+runningFileExt) }

// requireEndedByStop is what a stop leaves of a call whose command it ended: no
// result, and an answer from the next start.
func requireEndedByStop(t *testing.T, d *daemonClient, data string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		require.Equal(t, toolexec.ToolRequestRunning, d.results.state(id), "a cut off command has no result")
	}
	next := carryingDaemon(t, data)
	for _, id := range ids {
		require.Equal(t, toolexec.ErrorCodeDaemonRestarted, heldResponse(t, next, id).GetErrorCode())
	}
}

func TestAStopEndsTheCommandsOfTheCallsInFlight(t *testing.T) {
	for name, su := range shellDaemons {
		t.Run(name, func(t *testing.T) {
			noStopLimits(t)
			dir, data := t.TempDir(), t.TempDir()
			file := func(name string) string { return filepath.Join(dir, name) }
			d := shellDaemon(t, data, su)
			s := newTestSession(8)

			beginCall(t, d, "silent", dir, sayPID(file("silent"))+testcmd.Idle())
			beginCall(t, d, "parent", dir, fmt.Sprintf(`bash -c '%s%s' & %swait`, "echo $$ >"+file("child")+"; ", testcmd.Idle(), sayPID(file("parent"))))
			answered := beginExecRun(t, d, s, dir, sayPID(file("exec"))+testcmd.Idle())
			var procs []testProcess
			for _, name := range []string{"silent", "parent", "child", "exec"} {
				procs = append(procs, processIn(t, file(name)))
			}

			d.endCommands()
			requireGone(t, procs...)
			testkit.Receive(t, "exec.run's end", answered)
			resp := execAnswer(t, s)
			require.False(t, resp.GetSuccess())
			require.Equal(t, errEndedByStop.Error(), resp.GetErrorMessage())
			require.Empty(t, resp.GetPayload(), "never the output of a command that was cut off")
			requireEndedByStop(t, d, data, "silent", "parent")
		})
	}
}

// The gateway is usually gone by then, which must not hold the exit up.
func TestAStopEndsAnExecRunWhoseStreamIsClosed(t *testing.T) {
	noStopLimits(t)
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	s := newTestSession(0) // nobody reads
	s.end()
	answered := beginExecRun(t, d, s, dir, sayPID(filepath.Join(dir, "exec"))+testcmd.Idle())
	p := processIn(t, filepath.Join(dir, "exec"))
	d.endCommands()
	requireGone(t, p)
	testkit.Receive(t, "exec.run's end", answered)
}

// A command that is over keeps its result, even while its output is still read:
// here a process it left holds that open.
func TestAStopKeepsTheResultOfACommandThatIsOver(t *testing.T) {
	noStopLimits(t)
	set(t, &daemon.ExecWaitDelay, time.Hour) // only the end of that process ends the reading
	for name, su := range shellDaemons {
		t.Run(name, func(t *testing.T) {
			dir, data := t.TempDir(), t.TempDir()
			d := shellDaemon(t, data, su)
			s := newTestSession(8)
			script := func(name string) string {
				return fmt.Sprintf(`echo the result; bash -c 'echo $$ >%[1]s.left; %[2]s' & until [ -s %[1]s.left ]; do sleep 0.01; done; %[3]sexit 7`,
					filepath.Join(dir, name), testcmd.Idle(), sayPID(filepath.Join(dir, name)))
			}
			beginCall(t, d, "req-1", dir, script("call"))
			answered := beginExecRun(t, d, s, dir, script("exec"))
			left := []testProcess{processIn(t, filepath.Join(dir, "call.left")), processIn(t, filepath.Join(dir, "exec.left"))}
			for _, end := range []*daemon.CallEnd{d.calls.all()[0].end, d.execs.all()[0].end} {
				testkit.Eventually(t, "the daemon sees the shell over", func() bool { return !end.Running() })
				ended, wait := end.Stop(false)
				require.False(t, ended)
				require.True(t, wait, "its result is worth waiting for")
			}
			for _, p := range left {
				require.NoError(t, syscall.Kill(p.pid, syscall.SIGKILL))
			}

			d.endCommands()
			testkit.Receive(t, "exec.run's end", answered)
			resp := execAnswer(t, s)
			require.True(t, resp.GetSuccess(), resp.GetErrorMessage())
			var res daemon.CommandResult
			require.NoError(t, json.Unmarshal(resp.GetPayload(), &res))
			require.Equal(t, 7, res.ExitCode)

			require.Equal(t, toolexec.ToolRequestCompleted, d.results.state("req-1"))
			next := carryingDaemon(t, data)
			out := shellOutput(t, next, "req-1")
			require.Equal(t, 7, out.ExitCode)
			require.Equal(t, "the result\n", out.Stdout)
		})
	}
}

// Commands that end by themselves just as the stop comes: each has one end and
// its call one answer.
func TestAStopAndACommandsOwnEndNeverBothHappen(t *testing.T) {
	noStopLimits(t)
	const rounds, each = 8, 4
	own, stopped := 0, 0
	for round := range rounds {
		dir, data := t.TempDir(), t.TempDir()
		d := carryingDaemon(t, data)
		s := newTestSession(8)
		gate := filepath.Join(dir, "gate")
		script := func(name string) string {
			file := filepath.Join(dir, name)
			return fmt.Sprintf(`trap 'echo term >%[1]s.term; exit 143' TERM; %[2]swhile [ ! -e %[3]s ]; do :; done; echo the result; exit 7`,
				file, sayPID(file), gate)
		}
		names := []string{"exec"}
		answered := beginExecRun(t, d, s, dir, script("exec"))
		for i := range each {
			name := fmt.Sprintf("req-%d", i)
			names = append(names, name)
			beginCall(t, d, name, dir, script(name))
		}
		procs := map[string]testProcess{}
		for _, name := range names {
			procs[name] = processIn(t, filepath.Join(dir, name))
		}

		opened := make(chan error, 1)
		go func() {
			// Spread over the stop, from its start to its signals.
			for range round * 6000 {
				_ = d.upgrade.refusing()
			}
			opened <- os.WriteFile(gate, nil, 0o600)
		}()
		d.endCommands()
		requireGone(t, slices.Collect(maps.Values(procs))...)
		require.NoError(t, testkit.Receive(t, "the gate", opened))
		testkit.Receive(t, "exec.run's end", answered)

		resp := execAnswer(t, s)
		if resp.GetSuccess() {
			assert.NoFileExists(t, filepath.Join(dir, "exec.term"))
			assert.Contains(t, string(resp.GetPayload()), "the result")
		} else {
			assert.Equal(t, errEndedByStop.Error(), resp.GetErrorMessage())
		}
		finished := map[string]bool{}
		for _, name := range names[1:] {
			switch state := d.results.state(name); state {
			case toolexec.ToolRequestCompleted:
				own++
				finished[name] = true
				assert.NoFileExists(t, filepath.Join(dir, name+".term"), "a signal to a command whose result stands")
				assert.NoFileExists(t, markerOf(data, name), "a marker beside the result")
			case toolexec.ToolRequestRunning:
				stopped++
				assert.FileExists(t, markerOf(data, name))
			default:
				t.Fatalf("%s is %v", name, state)
			}
		}
		next := carryingDaemon(t, data)
		for _, name := range names[1:] {
			resp := heldResponse(t, next, name)
			if !finished[name] {
				assert.Equal(t, toolexec.ErrorCodeDaemonRestarted, resp.GetErrorCode())
				continue
			}
			out := shellOutput(t, next, name)
			assert.Equal(t, 7, out.ExitCode)
			assert.Equal(t, "the result\n", out.Stdout)
		}
	}
	t.Logf("%d calls ended by themselves, %d by the stop", own, stopped)
}

// logLines collects what is logged, for tests whose daemon logs beside them.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logLines) with(text string) (lines []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.SplitSeq(l.buf.String(), "\n") {
		if strings.Contains(line, text) {
			lines = append(lines, line)
		}
	}
	return lines
}

func collectLogs(t *testing.T) *logLines {
	t.Helper()
	l := &logLines{}
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return l
}

const markersNotRenewed = "Could not renew the running markers"

// A call that ends while its marker is renewed keeps its result, and the marker
// does not come back.
func TestACallThatEndsWhileItsMarkerIsRenewedKeepsItsResult(t *testing.T) {
	noStopLimits(t)
	logs := collectLogs(t)
	dir, data := t.TempDir(), t.TempDir()
	d := carryingDaemon(t, data)
	command, started, gate := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	d.results.touch = func(id string, at time.Time) error {
		assert.NoError(t, os.WriteFile(gate, nil, 0o600))
		testkit.Eventually(t, "the call has its result", func() bool { return d.results.state(id) == toolexec.ToolRequestCompleted })
		testkit.Eventually(t, "its marker is gone", func() bool { _, err := os.Stat(markerOf(data, id)); return err != nil })
		return d.results.store.touchRunning(id, at)
	}
	d.endCommands()
	require.NoFileExists(t, markerOf(data, "req-1"))
	require.Equal(t, 7, shellOutput(t, carryingDaemon(t, data), "req-1").ExitCode)
	require.Empty(t, logs.with(markersNotRenewed), "nothing is lost: there is a result")
}

// Whatever the disk does, the commands are ended, and the log says it once.
func TestAStopDoesNotDependOnTheDisk(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	for name, touch := range map[string]func(string, time.Time) error{
		"it hangs":     func(string, time.Time) error { <-hang; return nil },
		"it is full":   func(string, time.Time) error { return syscall.ENOSPC },
		"one of three": func(id string, _ time.Time) error { return map[string]error{"req-1": syscall.EIO}[id] },
	} {
		t.Run(name, func(t *testing.T) {
			set(t, &stopMarkersWithin, 50*time.Millisecond)
			set(t, &stopCommandsWithin, time.Hour)
			logs := collectLogs(t)
			dir, data := t.TempDir(), t.TempDir()
			d := carryingDaemon(t, data)
			d.results.touch = touch
			ids := []string{"req-1", "req-2", "req-3"}
			var procs []testProcess
			for _, id := range ids {
				beginCall(t, d, id, dir, sayPID(filepath.Join(dir, id))+testcmd.Idle())
				procs = append(procs, processIn(t, filepath.Join(dir, id)))
			}
			d.endCommands()
			requireGone(t, procs...)
			require.Len(t, logs.with(markersNotRenewed), 1)
			requireEndedByStop(t, d, data, ids...)
		})
	}
}

// The answer is kept for half an hour from the stop, not from the call's start.
func TestALongCallEndedByAStopIsStillAnswered(t *testing.T) {
	noStopLimits(t)
	dir, data := t.TempDir(), t.TempDir()
	d := carryingDaemon(t, data)
	beginCall(t, d, "req-1", dir, sayPID(filepath.Join(dir, "call"))+testcmd.Idle())
	processIn(t, filepath.Join(dir, "call"))
	began := time.Now().Add(-2 * resultHoldTTL)
	require.NoError(t, os.Chtimes(markerOf(data, "req-1"), began, began))
	d.endCommands()
	requireEndedByStop(t, d, data, "req-1")
}

func TestAStopKillsWhatIgnoresIt(t *testing.T) {
	for name, script := range map[string]string{
		"the command":                    `trap '' TERM; echo $$ >FILE; ` + testcmd.Idle(),
		"a child whose shell went first": `bash -c 'trap "" TERM; echo $$ >FILE; ` + testcmd.Idle() + `' >/dev/null 2>&1 & wait`,
	} {
		t.Run(name, func(t *testing.T) {
			noStopLimits(t)
			set(t, &daemon.ExecGraceDelay, 300*time.Millisecond)
			dir, data := t.TempDir(), t.TempDir()
			d := carryingDaemon(t, data)
			file := filepath.Join(dir, "call")
			beginCall(t, d, "req-1", dir, strings.ReplaceAll(script, "FILE", file))
			p := processIn(t, file)
			d.endCommands()
			requireGone(t, p)
			requireEndedByStop(t, d, data, "req-1")
		})
	}
}

// A command that does not end in time is counted, for the message of an exit
// that comes all the same.
func TestAStopDoesNotWaitForeverForACommand(t *testing.T) {
	set(t, &stopCommandsWithin, 100*time.Millisecond)
	set(t, &daemon.ExecGraceDelay, time.Hour)
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	was := runningClient.Swap(d)
	t.Cleanup(func() { runningClient.Store(was) })
	ignore := func(name string) string {
		return `trap '' TERM; ` + sayPID(filepath.Join(dir, name)) + testcmd.Idle()
	}
	beginCall(t, d, "req-1", dir, ignore("call"))
	answered := beginExecRun(t, d, newTestSession(8), dir, ignore("exec"))
	call, exec := processIn(t, filepath.Join(dir, "call")), processIn(t, filepath.Join(dir, "exec"))
	d.endCommands()
	require.True(t, call.running() && exec.running())
	require.Equal(t, 2, CommandsNotEnded())

	for _, p := range []testProcess{call, exec} {
		require.NoError(t, syscall.Kill(p.pid, syscall.SIGKILL))
	}
	testkit.Receive(t, "exec.run's end", answered)
	testkit.Eventually(t, "both are over", func() bool { return CommandsNotEnded() == 0 })
}

// From the stop on nothing new starts.
func TestNothingIsAdmittedOnceADaemonIsStopping(t *testing.T) {
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	s := newTestSession(8)
	d.endCommands()
	ran := filepath.Join(dir, "ran")
	require.Nil(t, d.prepareToolRequest(s, shellCall(t, "req-1", dir, "touch "+ran, false)))
	require.Equal(t, toolexec.ErrorCodeDaemonUpdating, sentToolResponse(t, s).GetErrorCode(), "it did not run, and is sent again")
	testkit.Receive(t, "exec.run's end", beginExecRun(t, d, s, dir, "touch "+ran))
	require.False(t, execAnswer(t, s).GetSuccess())
	require.NoFileExists(t, ran)
}

// A runtime that stops for an update leaves the commands to the next image.
func TestARuntimeThatStopsForAnUpdateEndsNoCommand(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	d := carryingDaemon(t, data)
	command, started, gate := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	runtime, stopRuntime := context.WithCancel(context.Background())
	stopRuntime()
	testkit.Receive(t, "the runtime's end", d.endCommandsAtStop(context.Background(), runtime))
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	require.Equal(t, 7, shellOutput(t, d, "req-1").ExitCode)
}

// A stop that comes during an update which is then not made: the commands are
// this image's again, and it ends them.
func TestAStopEndsTheCommandsAFailedUpdateGivesBack(t *testing.T) {
	for name, exited := range map[string]bool{"the runtime has stopped for it": true, "the runtime goes on": false} {
		t.Run(name, func(t *testing.T) {
			noStopLimits(t)
			dir, data := t.TempDir(), t.TempDir()
			d := carryingDaemon(t, data)
			was := runningClient.Swap(d)
			t.Cleanup(func() { runningClient.Store(was) })
			beginCall(t, d, "req-1", dir, sayPID(filepath.Join(dir, "call"))+testcmd.Idle())
			p := processIn(t, filepath.Join(dir, "call"))
			testkit.Eventually(t, "it can cross", func() bool { return d.blockingWork() == 0 })
			d.upgrade.mu.Lock()
			d.upgrade.exited = exited
			d.upgrade.mu.Unlock()

			// The swap has the call, and is held up behind it.
			reached, goOn := make(chan struct{}), make(chan struct{})
			hotswap.SetOwner(hotswap.KindTerminal, heldOwner{reached, goOn})
			t.Cleanup(func() { hotswap.SetOwner(hotswap.KindTerminal, terminal.NewManager()) })
			swapped := make(chan error, 1)
			go func() { swapped <- hotswap.SwapExec("/nonexistent/reliant", []string{"reliant"}, nil) }()
			testkit.Receive(t, "the swap", reached)

			stopped := make(chan struct{})
			go func() { defer close(stopped); EndCommands() }()
			testkit.Eventually(t, "the stop", func() bool {
				d.upgrade.mu.Lock()
				defer d.upgrade.mu.Unlock()
				return d.upgrade.stopping
			})
			close(goOn)
			require.ErrorIs(t, testkit.Receive(t, "the failed swap", swapped), os.ErrNotExist)
			testkit.Receive(t, "the stop's end", stopped)
			requireGone(t, p)
			requireEndedByStop(t, d, data, "req-1")
		})
	}
}

// heldOwner has nothing to hand over, and says so only once goOn closes.
type heldOwner struct{ reached, goOn chan struct{} }

func (o heldOwner) HandOff(bool) ([]hotswap.Process, func()) {
	close(o.reached)
	<-o.goOn
	return nil, nil
}

// A stop that comes when the new image has the call but not its command yet.
func TestAStopEndsACommandThatIsAboutToBeTakenOver(t *testing.T) {
	noStopLimits(t)
	dir, data := t.TempDir(), t.TempDir()
	old := carryingDaemon(t, data)
	beginCall(t, old, "req-1", dir, sayPID(filepath.Join(dir, "call"))+testcmd.Idle())
	p := processIn(t, filepath.Join(dir, "call"))
	testkit.Eventually(t, "it can cross", func() bool { return old.blockingWork() == 0 })
	procs, _ := old.HandOff(true)
	hotswap.Return(procs)

	next := startingDaemon(t, data)
	call := next.calls.all()[0]
	stopped := make(chan struct{})
	go func() { defer close(stopped); next.endCommands() }()
	testkit.Receive(t, "the stop reaches the call", call.ctx.Done())
	next.resumeCalls()
	testkit.Receive(t, "the stop's end", stopped)
	requireGone(t, p)
	requireEndedByStop(t, next, data, "req-1")
}

// And one the new image has taken over, which it started nothing for itself.
func TestAStopEndsACommandThatWasTakenOver(t *testing.T) {
	noStopLimits(t)
	dir, data := t.TempDir(), t.TempDir()
	old := carryingDaemon(t, data)
	beginCall(t, old, "req-1", dir, sayPID(filepath.Join(dir, "call"))+testcmd.Idle())
	p := processIn(t, filepath.Join(dir, "call"))
	testkit.Eventually(t, "it can cross", func() bool { return old.blockingWork() == 0 })
	procs, _ := old.HandOff(true)
	hotswap.Return(procs)

	next := carryingDaemon(t, data)
	call := next.calls.all()[0]
	testkit.Eventually(t, "the command is taken over", func() bool { return !call.carry.Resuming() && call.carry.CanCross() })
	next.endCommands()
	requireGone(t, p)
	requireEndedByStop(t, next, data, "req-1")
}

// The real runtime: a caller that cancels it is a stop, and the commands are
// over before the record says the daemon is gone.
func TestStartEndsTheCommandsBeforeItReturns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, data := t.TempDir(), t.TempDir()
	was := runningClient.Load()
	t.Cleanup(func() { runningClient.Store(was) })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	tools.GetToolRegistry() // Start loads it: see shellDaemon
	returned := make(chan error, 1)
	go func() { returned <- Start(ctx, StartOptions{BootstrapConfig: testBootstrapConfig(data)}) }()
	testkit.Eventually(t, "the daemon runs", func() bool { _, err := daemonstate.Read(data); return err == nil })
	d := runningClient.Load()
	// Slow to go, so that a Start that did not wait would be back before it.
	beginCall(t, d, "req-1", dir, `trap 'sleep 0.5; exit 1' TERM; `+sayPID(filepath.Join(dir, "call"))+testcmd.Idle())
	p := processIn(t, filepath.Join(dir, "call"))

	stop()
	_ = testkit.Receive(t, "Start returns", returned)
	require.False(t, p.running())
	_, err := daemonstate.Read(data)
	require.ErrorIs(t, err, os.ErrNotExist)
	requireEndedByStop(t, d, data, "req-1")
}
