// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/testcmd"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// lockedBuffer lets a test read output while the goroutine under test is still
// writing it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// writeRecordForPID stamps a runtime record naming pid, the way a live daemon
// would, so `stop` has something to read.
func writeRecordForPID(t *testing.T, dataDir string, pid int) {
	t.Helper()
	require.NoError(t, daemonstate.Init(dataDir, daemonstate.Startup{GatewayURL: "http://localhost:29190", TLSMode: "h2c"}))
	state, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	state.PID = pid
	state.Stream = daemonstate.StreamConnected
	data, err := json.MarshalIndent(state, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(daemonstate.Path(dataDir), data, 0o644))
}

func runDaemonStop(t *testing.T, dataDir string, args ...string) (string, error) {
	t.Helper()
	root := NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"daemon", "stop", "--data-dir", dataDir}, args...))
	err := root.Execute()
	return out.String(), err
}

// startUnrelatedProcess runs body in a process that is NOT a descendant of the
// test — the shell that launches it exits immediately, so the process is
// reparented away and the test never reaps it.
//
// body must create the file "$READY" once it is ready to be signalled (after
// installing any trap); startUnrelatedProcess returns only then. It used to
// sleep a fixed 300ms instead, and under load the SIGTERM arrived before the
// shell had run `trap "" TERM`: the process exited gracefully and the
// escalation test failed — 23 of 30 runs on a machine at load ~110.
//
// That shape is the point. `stop` never has the daemon as a child, and it waited
// on os.Process.Wait, which needs one: against a non-child Wait returns ECHILD
// in microseconds. Spawning the target as a direct child would also make it a
// zombie on exit — still "alive" to a signal-0 probe — which is a condition
// `stop` cannot encounter and must not be tested against.
func startUnrelatedProcess(t *testing.T, body string) int {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	// The child's stdout must be redirected away: it would otherwise inherit
	// this pipe and hold it open for its whole life, so Output() — which reads
	// to EOF — would never return.
	launcher := exec.Command("sh", "-c", body+` >/dev/null 2>&1 & echo $!`)
	launcher.Env = append(os.Environ(), "READY="+ready)
	out, err := launcher.Output()
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	require.NoError(t, err)
	t.Cleanup(func() {
		if process, err := os.FindProcess(pid); err == nil {
			_ = process.Signal(syscall.SIGKILL)
		}
	})

	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, 30*time.Second, 10*time.Millisecond, "the process never signalled it was ready")
	require.True(t, daemonProcessAlive(pid))
	return pid
}

// setDaemonStopGraces swaps the stop and kill graces for one test, so the
// escalation paths run without waiting out the real 12s + 5s. The logic under
// test does not depend on the values: each grace is one awaitExit deadline,
// and a deadline that is waited out fully is just as waited out at 50ms. Not
// for parallel tests: it swaps package state.
func setDaemonStopGraces(t *testing.T, stop, kill time.Duration) {
	t.Helper()
	prevStop, prevKill := daemonStopGrace, daemonKillGrace
	daemonStopGrace, daemonKillGrace = stop, kill
	t.Cleanup(func() { daemonStopGrace, daemonKillGrace = prevStop, prevKill })
}

// The graces the tests shrink still have to hold their production ordering:
// the daemon's own watchdog (daemonShutdownGrace) must fire before `stop`
// gives up on SIGTERM, or a healthy daemon gets escalated to SIGKILL.
func TestDaemonShutdownGraceBeatsStopGrace(t *testing.T) {
	require.Less(t, daemonShutdownGrace, daemonStopGrace)
	require.Less(t, daemonEndCommandsAfter+shell.KillGraceTimeout, daemonShutdownGrace, "a command that ignores SIGTERM is killed in time")
	require.Positive(t, daemonKillGrace)
}

// The defect. `stop` sent SIGTERM and then waited on os.Process.Wait, which
// against a non-child returns "wait: no child processes" immediately; the error
// was discarded, so the wait was a ~20us no-op, the 10-second escalation behind
// it was unreachable, and "Daemon stopped" was printed over a live daemon whose
// runtime record had just been deleted.
func TestStopDoesNotReportSuccessUntilTheProcessIsGone(t *testing.T) {
	// The process ignores SIGTERM, so the stop grace is waited out in full:
	// that is the part worth shrinking. The kill grace keeps its real value,
	// because awaitExit returns the moment the SIGKILLed process is reaped and
	// a loaded machine can take a while to reap it.
	setDaemonStopGraces(t, 300*time.Millisecond, daemonKillGrace)
	dataDir := t.TempDir()
	pid := startUnrelatedProcess(t, `sh -c 'trap "" TERM; : >"$READY"; `+testcmd.Idle()+`'`)
	writeRecordForPID(t, dataDir, pid)

	out, err := runDaemonStop(t, dataDir)

	require.NoError(t, err, "SIGKILL escalation must succeed against a process that only ignores SIGTERM")
	require.False(t, daemonProcessAlive(pid),
		"stop returned, so the daemon must actually be gone")
	require.Contains(t, out, "escalating to SIGKILL",
		"the escalation must be reported, not silent")
	require.NotContains(t, out, "Daemon stopped (PID",
		"a process that ignored SIGTERM did not stop gracefully and must not be reported as if it had")

	_, readErr := daemonstate.Read(dataDir)
	require.True(t, os.IsNotExist(readErr), "a confirmed-dead daemon's record is removed")
}

// A daemon that exits on SIGTERM is reported as stopped, and only then.
func TestStopReportsSuccessWhenTheProcessExitsGracefully(t *testing.T) {
	dataDir := t.TempDir()
	pid := startUnrelatedProcess(t, `sh -c ': >"$READY"; `+testcmd.Idle()+`'`)
	writeRecordForPID(t, dataDir, pid)

	out, err := runDaemonStop(t, dataDir)

	require.NoError(t, err)
	require.Contains(t, out, "Daemon stopped")
	require.False(t, daemonProcessAlive(pid))
	require.NotContains(t, out, "escalating")
}

// The case that started the incident, in the shape that matters: when the
// process cannot be killed, `stop` must say so, exit non-zero, and above all
// LEAVE THE RECORD. A missing record over a live process is strictly worse than
// a stale one — `status` then says "no daemon running" and `start` creates a
// second daemon under the same gateway identity.
func TestStopKeepsTheRecordAndFailsWhenTheProcessSurvives(t *testing.T) {
	// The fake process never dies, so both graces are waited out in full.
	setDaemonStopGraces(t, 50*time.Millisecond, 50*time.Millisecond)
	dataDir := t.TempDir()
	writeRecordForPID(t, dataDir, 4242)

	var signals []syscall.Signal
	immortal := processControl{
		alive: func(int) bool { return true },
		signal: func(_ int, sig syscall.Signal) error {
			signals = append(signals, sig)
			return nil
		},
	}

	var out bytes.Buffer
	err := stopDaemonProcess(&out, immortal, dataDir, 4242, false)

	require.Error(t, err, "stop must not claim a success it has not verified")
	require.Contains(t, err.Error(), "still running")
	require.Contains(t, out.String(), "STILL RUNNING")
	require.Equal(t, []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}, signals,
		"stop must escalate before giving up")

	state, readErr := daemonstate.Read(dataDir)
	require.NoError(t, readErr, "the record must survive: a live daemon has to stay visible")
	require.Equal(t, 4242, state.PID)
}

// A record naming a PID that is already gone is cleared without signalling
// anything — signalling a recycled PID would kill an unrelated process.
func TestStopClearsAStaleRecordWithoutSignalling(t *testing.T) {
	dataDir := t.TempDir()
	writeRecordForPID(t, dataDir, 4242)

	signalled := false
	dead := processControl{
		alive:  func(int) bool { return false },
		signal: func(int, syscall.Signal) error { signalled = true; return nil },
	}

	var out bytes.Buffer
	require.NoError(t, stopDaemonProcess(&out, dead, dataDir, 4242, false))
	require.False(t, signalled, "a dead PID must not be signalled")
	require.Contains(t, out.String(), "stale runtime record")

	_, readErr := daemonstate.Read(dataDir)
	require.True(t, os.IsNotExist(readErr))
}

// The incident: on a cloud machine every shell inherits the managed daemon's
// DAEMON_DATA_DIR, so a bare `daemon stop` in an agent's shell resolved to the
// machine's own daemon and stopped it. A managed daemon's lifecycle belongs to
// the platform; stop refuses it and signals nothing.
func TestStopRefusesAManagedDaemon(t *testing.T) {
	dataDir := t.TempDir()
	pid := startUnrelatedProcess(t, `sh -c ': >"$READY"; `+testcmd.Idle()+`'`)
	writeRecordForPID(t, dataDir, pid)
	state, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	state.Managed = true
	data, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(daemonstate.Path(dataDir), data, 0o644))

	out, err := runDaemonStop(t, dataDir)

	require.Error(t, err)
	require.Contains(t, err.Error(), "managed")
	require.NotContains(t, out, "Stopping daemon")
	require.True(t, daemonProcessAlive(pid), "a refused stop must not signal the daemon")
	_, readErr := daemonstate.Read(dataDir)
	require.NoError(t, readErr, "a refused stop leaves the record alone")
}

// TestDaemonStopAncestorHelper is the child half of
// TestStopRefusesTheDaemonItRunsUnder: it names its own parent as the daemon
// and runs `daemon stop` against it.
func TestDaemonStopAncestorHelper(t *testing.T) {
	dataDir := os.Getenv("STOP_ANCESTOR_HELPER_DATA_DIR")
	if dataDir == "" {
		t.Skip("helper process for TestStopRefusesTheDaemonItRunsUnder")
	}
	writeRecordForPID(t, dataDir, os.Getppid())
	out, err := runDaemonStop(t, dataDir)
	fmt.Print(out)
	if err != nil {
		fmt.Println("STOP-ERROR:", err)
	}
}

// The general form of the incident, laptop or cloud: a shell an agent runs is
// a descendant of the daemon that runs the agent, so stopping that daemon ends
// the session that asked. The daemon here is a disposable shell whose child
// runs `daemon stop` against it; without the refusal the shell is signalled
// and never prints that it survived.
func TestStopRefusesTheDaemonItRunsUnder(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("process ancestry is read on linux and darwin only")
	}
	shell := exec.Command("sh", "-c",
		`"$0" -test.run='^TestDaemonStopAncestorHelper$' -test.count=1; echo SHELL-SURVIVED`, os.Args[0])
	shell.Env = append(os.Environ(), "STOP_ANCESTOR_HELPER_DATA_DIR="+t.TempDir())
	out, _ := shell.CombinedOutput()

	require.Contains(t, string(out), "STOP-ERROR", "stop must refuse")
	require.Contains(t, string(out), "runs inside", "and say why")
	require.NotContains(t, string(out), "Stopping daemon")
	require.Contains(t, string(out), "SHELL-SURVIVED", "the daemon it runs under must not be signalled")
}

func TestStopWithoutARecordSaysSo(t *testing.T) {
	out, err := runDaemonStop(t, t.TempDir())
	require.NoError(t, err)
	require.Contains(t, out, "No daemon running")
}

// --force does not get to skip verification either.
func TestForceStopStillVerifiesTheProcessIsGone(t *testing.T) {
	setDaemonStopGraces(t, 50*time.Millisecond, 50*time.Millisecond)
	dataDir := t.TempDir()
	writeRecordForPID(t, dataDir, 4242)

	immortal := processControl{
		alive:  func(int) bool { return true },
		signal: func(int, syscall.Signal) error { return nil },
	}

	var out bytes.Buffer
	err := stopDaemonProcess(&out, immortal, dataDir, 4242, true)

	require.Error(t, err)
	require.NotContains(t, out.String(), "Daemon stopped")
	_, readErr := daemonstate.Read(dataDir)
	require.NoError(t, readErr, "the record must survive a failed force-kill too")
}

// An unattended daemon has nobody to press Ctrl+C a second time. Graceful
// shutdown walks code that can block on a peer that stopped reading or a child
// that ignores SIGTERM, so the whole path is bounded: when the deadline passes,
// the process exits rather than lingering with its gateway registration held.
// It exits 0, as the stop was asked for, although ending the commands hangs too.
func TestShutdownForceExitsWhenGracefulShutdownDoesNotFinish(t *testing.T) {
	// On synctest's clock, which stands still while anything runs: the limit on
	// the count is over only when the count hangs, however slow the machine is.
	synctest.Test(t, func(t *testing.T) {
		sigCh := make(chan os.Signal, 2)
		canceled := make(chan struct{})
		exited := make(chan int, 1)
		ending, hang := make(chan struct{}), make(chan struct{})
		endTimer, graceTimer := make(chan time.Time, 1), make(chan time.Time, 1)
		defer close(hang)
		var out lockedBuffer

		go watchShutdownSignals(sigCh, &out, shutdownWatch{
			cancel: func() { close(canceled) }, exit: func(code int) { exited <- code },
			grace: daemonShutdownGrace, endAfter: daemonEndCommandsAfter,
			endTimer: endTimer, graceTimer: graceTimer,
			endCommands: func() { close(ending); <-hang },
			notEnded:    func() int { return 2 },
		})

		sigCh <- syscall.SIGTERM
		select {
		case <-canceled:
		case <-time.After(5 * time.Second):
			t.Fatal("the first signal must start a graceful shutdown")
		}

		endTimer <- time.Time{}
		<-ending
		graceTimer <- time.Time{}

		select {
		case code := <-exited:
			require.Equal(t, 0, code)
		case <-time.After(5 * time.Second):
			t.Fatal("a graceful shutdown that never finishes must still end the process")
		}
		require.Contains(t, out.String(), "did not finish within")
		require.Contains(t, out.String(), "not ended in time: 2")
		select {
		case <-ending:
		default:
			t.Fatal("the background commands were not ended before the exit")
		}
	})
}

// A process that was held up for seconds finds both times over, and select takes
// either first. The exit still waits for the end of the commands, up to a second
// after that began. On time that is long past, and the exit adds no wait.
func TestShutdownExitWaitsForTheEndOfTheCommands(t *testing.T) {
	for name, tc := range map[string]struct {
		heldUp     bool
		ending     time.Duration // how long ending the commands takes
		exitsAfter time.Duration
		ended      int32 // how often they had been ended at the exit
	}{
		"held up":                      {heldUp: true, ending: 200 * time.Millisecond, exitsAfter: 200 * time.Millisecond, ended: 1},
		"held up, and the end hangs":   {heldUp: true, ending: time.Hour, exitsAfter: time.Second},
		"in time, but the end hangs":   {ending: time.Hour, exitsAfter: daemonShutdownGrace},
		"in time, and the end is done": {ending: time.Second, exitsAfter: daemonShutdownGrace, ended: 1},
	} {
		t.Run(name, func(t *testing.T) {
			for range 50 {
				synctest.Test(t, func(t *testing.T) {
					defer time.Sleep(tc.ending) // the clock stops with this function
					var endTimer, graceTimer chan time.Time
					if tc.heldUp {
						endTimer, graceTimer = make(chan time.Time, 1), make(chan time.Time, 1)
						endTimer <- time.Time{}
						graceTimer <- time.Time{}
					}
					sigCh := make(chan os.Signal, 2)
					var began, ended atomic.Int32
					endedAtExit := make(chan int32, 1)
					var out lockedBuffer
					start := time.Now()
					go watchShutdownSignals(sigCh, &out, shutdownWatch{
						cancel: func() {}, exit: func(int) { endedAtExit <- ended.Load() },
						grace: daemonShutdownGrace, endAfter: daemonEndCommandsAfter,
						endTimer: endTimer, graceTimer: graceTimer,
						endCommands: func() { began.Add(1); time.Sleep(tc.ending); ended.Add(1) },
						notEnded:    func() int { return 0 },
					})
					sigCh <- syscall.SIGTERM
					require.Equal(t, tc.ended, <-endedAtExit, "how often the commands had been ended at the exit")
					require.Equal(t, tc.exitsAfter, time.Since(start), "when the exit came")
					require.EqualValues(t, 1, began.Load(), "the commands are ended once")
				})
			}
		})
	}
}

// Counting what was not ended may hang on the lock that holds the shutdown up,
// and clearing the runtime record on the disk that does.
func TestShutdownForceExitsWhenTheCountAndTheDiskHang(t *testing.T) {
	sigCh := make(chan os.Signal, 2)
	exited := make(chan int, 1)
	hang := make(chan struct{})
	defer close(hang)
	graceTimer := make(chan time.Time, 1)
	var out lockedBuffer

	go watchShutdownSignals(sigCh, &out, shutdownWatch{
		cancel: func() {}, exit: func(code int) { exited <- code },
		grace: daemonShutdownGrace, endTimer: make(chan time.Time), graceTimer: graceTimer,
		notEnded: func() int { <-hang; return 0 }, clearRecord: func() { <-hang },
	})
	sigCh <- syscall.SIGTERM
	graceTimer <- time.Time{}
	select {
	case code := <-exited:
		require.Equal(t, 0, code)
	case <-time.After(5 * time.Second):
		t.Fatal("the exit waited for the count")
	}
	require.Contains(t, out.String(), "not ended in time: unknown")
}

// The forced exit leaves no runtime record that claims this daemon runs. One
// that names another process is not this daemon's to remove.
func TestShutdownForceExitClearsItsOwnRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		pid  int
		want error
	}{
		"its own":           {pid: os.Getpid(), want: os.ErrNotExist},
		"another process's": {pid: os.Getpid() + 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, daemonstate.Init(dir, daemonstate.Startup{}))
			state, err := daemonstate.Read(dir)
			require.NoError(t, err)
			require.Equal(t, os.Getpid(), state.PID)
			state.PID = tc.pid
			raw, err := json.Marshal(state)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(daemonstate.Path(dir), raw, 0o600))

			// As above: the limit on the disk does not run while the disk works.
			synctest.Test(t, func(t *testing.T) {
				sigCh := make(chan os.Signal, 2)
				recordAtExit := make(chan error, 1)
				graceTimer := make(chan time.Time, 1)
				var out lockedBuffer
				go watchShutdownSignals(sigCh, &out, shutdownWatch{
					cancel: func() {}, grace: daemonShutdownGrace,
					endTimer: make(chan time.Time), graceTimer: graceTimer,
					notEnded: func() int { return 0 }, clearRecord: func() { clearOwnRecord(dir) },
					exit: func(int) { _, err := daemonstate.Read(dir); recordAtExit <- err },
				})
				sigCh <- syscall.SIGTERM
				graceTimer <- time.Time{}
				require.ErrorIs(t, <-recordAtExit, tc.want)
			})
		})
	}
}

// The interactive escape hatch still works, and beats the deadline.
func TestSecondSignalForceExitsImmediately(t *testing.T) {
	sigCh := make(chan os.Signal, 2)
	exited := make(chan int, 1)
	var out lockedBuffer

	go watchShutdownSignals(sigCh, &out, shutdownWatch{
		cancel: func() {}, exit: func(code int) { exited <- code },
		grace: time.Minute, endAfter: time.Minute,
	})

	sigCh <- syscall.SIGINT
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "Shutting down") },
		5*time.Second, 10*time.Millisecond)
	sigCh <- syscall.SIGINT

	select {
	case code := <-exited:
		require.Equal(t, 130, code)
	case <-time.After(5 * time.Second):
		t.Fatal("a second signal must force-exit without waiting out the deadline")
	}
}

// The first signal is explained before anything shuts down: by the time the
// daemon has stopped, the commands in flight — often including the one that
// sent the signal — are gone.
func TestShutdownDescribesTheFirstSignalBeforeCancelling(t *testing.T) {
	sigCh := make(chan os.Signal, 2)
	canceled := make(chan string, 1)
	var out lockedBuffer
	var got os.Signal

	go watchShutdownSignals(sigCh, &out, shutdownWatch{
		cancel: func() { canceled <- out.String() }, exit: func(int) {},
		grace: time.Minute, endAfter: time.Minute, // reached when the package runs on for that long
		endCommands: func() {}, notEnded: func() int { return 0 },
		describe: func(sig os.Signal) string {
			got = sig
			return "Stop signal terminated after 1m0s up\n"
		},
	})

	sigCh <- syscall.SIGTERM
	select {
	case before := <-canceled:
		require.Equal(t, syscall.SIGTERM, got)
		require.Contains(t, before, "Stop signal terminated after 1m0s up")
	case <-time.After(5 * time.Second):
		t.Fatal("the first signal must start a graceful shutdown")
	}
}
