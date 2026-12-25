// Copyright (c) 2026 Reliant Labs
//go:build !windows

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// fastRestartWaits keeps a test's waits short; the flow is the same.
var fastRestartWaits = restartWaits{
	ack:       50 * time.Millisecond,
	exitSlack: 50 * time.Millisecond,
	comeBack:  50 * time.Millisecond,
	poll:      time.Millisecond,
}

const (
	oldDaemonPID = 4242
	newDaemonPID = 4343
)

// writeRestartRecord writes the runtime record a daemon would, verbatim.
func writeRestartRecord(t *testing.T, dataDir string, state daemonstate.State) {
	t.Helper()
	data, err := json.MarshalIndent(state, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(daemonstate.Path(dataDir), data, 0o644))
}

func restartableState(pid int) daemonstate.State {
	return daemonstate.State{
		PID: pid, Stream: daemonstate.StreamConnected, Executable: "/usr/bin/reliant", Revision: "0123456789abcdef",
		Supervisor: "systemd:reliant-daemon.service", RestartRequests: true, RestartGuard: true,
	}
}

// fakeRestartDaemon plays a daemon and its supervisor through the process
// seam: signals are recorded, and each liveness check of the old daemon
// advances its script by one step.
type fakeRestartDaemon struct {
	t       *testing.T
	dataDir string
	signals []syscall.Signal
	request daemonstate.RestartRequest
	// onSignal runs when the restart signal arrives; nil ignores it, as a
	// daemon too old to listen would.
	onSignal func(req daemonstate.RestartRequest)
	// steps run at successive liveness checks of the old daemon; one
	// returning false is the old daemon gone.
	steps    []func() bool
	newAlive bool
}

func (f *fakeRestartDaemon) control() processControl {
	return processControl{
		alive: func(pid int) bool {
			if pid == newDaemonPID {
				return f.newAlive
			}
			if len(f.steps) == 0 {
				return true
			}
			step := f.steps[0]
			f.steps = f.steps[1:]
			return step()
		},
		signal: func(pid int, sig syscall.Signal) error {
			require.Equal(f.t, oldDaemonPID, pid)
			f.signals = append(f.signals, sig)
			if f.onSignal == nil {
				return nil
			}
			req, ok, err := daemonstate.TakeRestartRequest(f.dataDir, time.Now())
			require.NoError(f.t, err)
			require.True(f.t, ok, "the request is written before the signal")
			f.request = req
			f.onSignal(req)
			return nil
		},
	}
}

func (f *fakeRestartDaemon) setUpgrade(up daemonstate.Upgrade) {
	state := restartableState(oldDaemonPID)
	state.Upgrade = &up
	writeRestartRecord(f.t, f.dataDir, state)
}

// The whole drained restart: the request reaches the daemon, its progress
// is printed, and the command ends when the supervisor's new daemon is up.
func TestRestartDrainFollowsTheDaemonToItsSuccessor(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	deadline := time.Now().Add(2 * time.Minute)
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}
	f.onSignal = func(req daemonstate.RestartRequest) {
		f.setUpgrade(daemonstate.Upgrade{State: "updating", RequestID: req.ID, Running: 2, Deadline: deadline})
	}
	f.steps = []func() bool{
		func() bool { return true },
		func() bool {
			f.setUpgrade(daemonstate.Upgrade{State: "drained", RequestID: f.request.ID, Deadline: deadline, Detail: "drained: nothing is running"})
			return true
		},
		func() bool {
			// It exits; systemd starts the next one, which rewrites the record.
			writeRestartRecord(t, dataDir, restartableState(newDaemonPID))
			f.newAlive = true
			return false
		},
	}
	out := &lockedBuffer{}

	err := restartDaemonProcess(context.Background(), out, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{drain: true, timeout: 2 * time.Minute}, fastRestartWaits)
	require.NoError(t, err, out.String())

	assert.Equal(t, []syscall.Signal{syscall.SIGUSR2}, f.signals, "the restart signal only: nothing is stopped any other way")
	assert.True(t, f.request.Drain)
	assert.Equal(t, (2 * time.Minute).Milliseconds(), f.request.TimeoutMs)
	assert.NotEmpty(t, f.request.ID)
	got := out.String()
	assert.Contains(t, got, "Draining: 2 tool call(s) or command(s) running")
	assert.Contains(t, got, "Drained: drained: nothing is running")
	assert.Contains(t, got, "Daemon PID 4242 exited to be restarted (status 75)")
	assert.Contains(t, got, "Daemon restarted: PID 4242 → 4343 (systemd:reliant-daemon.service)")
}

// A daemon from before `daemon restart`, or one nothing would start again, is
// refused before anything is sent to it.
func TestRestartRefusesWithoutSignalling(t *testing.T) {
	cases := map[string]struct {
		mutate func(*daemonstate.State)
		want   string
	}{
		"predates the command": {mutate: func(s *daemonstate.State) { s.RestartRequests = false }, want: "predates `reliant daemon restart`"},
		"no supervisor":        {mutate: func(s *daemonstate.State) { s.Supervisor = "" }, want: "nothing would start it again"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			state := restartableState(oldDaemonPID)
			tc.mutate(&state)
			writeRestartRecord(t, dataDir, state)
			f := &fakeRestartDaemon{t: t, dataDir: dataDir}

			err := restartDaemonProcess(context.Background(), &lockedBuffer{}, f.control(), dataDir, state,
				restartRequest{drain: true}, fastRestartWaits)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "Nothing was stopped")
			assert.Empty(t, f.signals)
			_, statErr := os.Stat(daemonstate.RestartRequestPath(dataDir))
			assert.True(t, os.IsNotExist(statErr), "no request is left behind")
		})
	}
}

// A daemon that never acknowledges is left running, and the request it never
// took is removed so no later signal acts on it.
func TestRestartUnacknowledgedLeavesTheDaemonRunning(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	f := &fakeRestartDaemon{t: t, dataDir: dataDir} // ignores the signal

	err := restartDaemonProcess(context.Background(), &lockedBuffer{}, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{drain: true}, fastRestartWaits)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not acknowledge")
	assert.Contains(t, err.Error(), "nothing was stopped")
	assert.Equal(t, []syscall.Signal{syscall.SIGUSR2}, f.signals, "no escalation to a stop")
	_, statErr := os.Stat(daemonstate.RestartRequestPath(dataDir))
	assert.True(t, os.IsNotExist(statErr))
}

// A daemon that exited with nothing starting it again is reported with its
// own exit status and what to check.
func TestRestartReportsADaemonThatDoesNotComeBack(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}
	f.onSignal = func(req daemonstate.RestartRequest) {
		f.setUpgrade(daemonstate.Upgrade{State: "upgrading", RequestID: req.ID})
	}
	f.steps = []func() bool{func() bool { return false }}

	err := restartDaemonProcess(context.Background(), &lockedBuffer{}, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{}, fastRestartWaits)
	var exitErr *restartExitError
	require.True(t, errors.As(err, &exitErr), "%v", err)
	assert.Equal(t, restartExitNotBack, exitErr.ExitCode())
	assert.Contains(t, err.Error(), "Restart=on-failure")
	assert.Contains(t, err.Error(), "systemctl status reliant-daemon.service")
	assert.False(t, f.request.Drain)
}

// A daemon still running well past its drain deadline is reported, not
// stopped.
func TestRestartReportsADaemonThatDoesNotExit(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}
	f.onSignal = func(req daemonstate.RestartRequest) {
		f.setUpgrade(daemonstate.Upgrade{State: "updating", RequestID: req.ID, Running: 1, Deadline: time.Now()})
	}

	err := restartDaemonProcess(context.Background(), &lockedBuffer{}, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{drain: true}, fastRestartWaits)
	var exitErr *restartExitError
	require.True(t, errors.As(err, &exitErr), "%v", err)
	assert.Equal(t, restartExitStillRunning, exitErr.ExitCode())
	assert.Equal(t, []syscall.Signal{syscall.SIGUSR2}, f.signals)
}

// The flags are checked before anything is read or sent.
func TestRestartFlagValidation(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"timeout past the limit": {args: []string{"--drain", "--timeout", "11m"}, want: "--timeout must be between 0 and 10m0s"},
		"timeout without drain":  {args: []string{"--timeout", "1m"}, want: "use it with --drain"},
		"no daemon":              {args: []string{"--drain"}, want: "no daemon running"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := NewRootCmd()
			out := &lockedBuffer{}
			root.SetOut(out)
			root.SetErr(out)
			root.SetArgs(append([]string{"daemon", "restart", "--data-dir", t.TempDir()}, tc.args...))
			err := root.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A guarding daemon refused the restart because other chats have calls
// running: the command lists them, says how to restart anyway, and the daemon
// is untouched. The request carries the chat the command runs in.
func TestRestartRefusedWhileOtherChatsRun(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}
	f.onSignal = func(req daemonstate.RestartRequest) {
		f.setUpgrade(daemonstate.Upgrade{State: daemonstate.UpgradeRefused, RequestID: req.ID,
			Chats: []daemonstate.ChatCalls{{ChatID: "chat-a", Calls: 2}, {ChatID: "chat-b", Calls: 1}}})
	}
	out := &lockedBuffer{}

	err := restartDaemonProcess(context.Background(), out, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{drain: true, fromChat: "chat-mine"}, fastRestartWaits)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 other chat(s) have 3 tool call(s) running here")
	assert.Contains(t, err.Error(), "chat chat-a: 2 tool call(s)")
	assert.Contains(t, err.Error(), "--interrupting-chats")
	assert.Equal(t, "chat-mine", f.request.FromChat)
	assert.False(t, f.request.InterruptChats)
	assert.Len(t, f.signals, 1, "nothing but the request was sent")
	assert.NotContains(t, out.String(), "Asked daemon", "no restart was started")
}

// At a terminal the person is asked; yes sends the request again accepting
// the pause, and the restart goes ahead.
func TestRestartAsksAtATerminal(t *testing.T) {
	dataDir := t.TempDir()
	writeRestartRecord(t, dataDir, restartableState(oldDaemonPID))
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}
	var requests []daemonstate.RestartRequest
	f.onSignal = func(req daemonstate.RestartRequest) {
		requests = append(requests, req)
		if !req.InterruptChats {
			f.setUpgrade(daemonstate.Upgrade{State: daemonstate.UpgradeRefused, RequestID: req.ID,
				Chats: []daemonstate.ChatCalls{{ChatID: "chat-a", Calls: 1}}})
			return
		}
		f.setUpgrade(daemonstate.Upgrade{State: "updating", RequestID: req.ID, Running: 1})
		f.steps = []func() bool{func() bool {
			writeRestartRecord(t, dataDir, restartableState(newDaemonPID))
			f.newAlive = true
			return false
		}}
	}
	out := &lockedBuffer{}
	confirm := confirmInterruptingChats(strings.NewReader("y\n"), out)

	err := restartDaemonProcess(context.Background(), out, f.control(), dataDir, restartableState(oldDaemonPID),
		restartRequest{drain: true, confirm: confirm}, fastRestartWaits)
	require.NoError(t, err, out.String())
	require.Len(t, requests, 2)
	assert.False(t, requests[0].InterruptChats)
	assert.True(t, requests[1].InterruptChats)
	assert.Contains(t, out.String(), "Restart anyway? [y/N]")
	assert.Contains(t, out.String(), "Daemon restarted: PID 4242 → 4343")
}

// Anything but yes is no.
func TestRestartConfirmDefaultsToNo(t *testing.T) {
	chats := []daemonstate.ChatCalls{{ChatID: "c", Calls: 1}}
	for _, answer := range []string{"\n", "n\n", "nope\n", ""} {
		assert.False(t, confirmInterruptingChats(strings.NewReader(answer), io.Discard)(chats), "%q", answer)
	}
	assert.True(t, confirmInterruptingChats(strings.NewReader("YES\n"), io.Discard)(chats))
}

// A daemon from before the guard cannot say whose work it would pause: the
// command asks for --interrupting-chats before sending anything.
func TestRestartOfAnUnguardedDaemonNeedsTheFlag(t *testing.T) {
	dataDir := t.TempDir()
	old := restartableState(oldDaemonPID)
	old.RestartGuard = false
	writeRestartRecord(t, dataDir, old)
	f := &fakeRestartDaemon{t: t, dataDir: dataDir}

	err := restartDaemonProcess(context.Background(), &lockedBuffer{}, f.control(), dataDir, old,
		restartRequest{drain: true}, fastRestartWaits)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--interrupting-chats")
	assert.Empty(t, f.signals)
}
