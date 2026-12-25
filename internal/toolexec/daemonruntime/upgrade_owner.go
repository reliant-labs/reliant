// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"fmt"
	"os"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// The owner's restart: `reliant daemon restart`, run by the person whose
// machine this is (daemonstate/restart.go is the contract with the CLI).
//
// A person's daemon never drains on its own (owner decision D6, see
// upgrade_drain.go): this is its owner asking for exactly that, typically
// after `reliant update` replaced the binary a systemd unit runs. It is the
// managed drain, run for the owner:
//
//  1. The daemon reports UPDATING on its heartbeat, so the gateway stops
//     routing new tool requests here, and refuses any that still arrive with
//     toolexec.ErrorCodeDaemonUpdating; their senders re-send them after the
//     restart. New daemon commands are refused the same way.
//  2. Running tool calls and commands finish, until none is left or the
//     deadline passes: the request's timeout, capped at upgradeMaxDrain (D5).
//     A restart without a drain has its deadline now.
//  3. The daemon reports DRAINED and exits with an upgrade exit
//     (ErrUpgradeExit, UpgradeExitCode): its supervisor starts it again —
//     systemd's Restart=on-failure, the desktop app — on whatever binary is
//     installed by then. There is no pod to roll, so it does not wait for
//     one as a managed drain does.
//
// Background processes end at the exit, as at any stop: KillAllRunning
// (daemon.go) is unchanged. Only a self-update's exec in place hands them to
// the next binary (upgrade_self.go).

// watchRestartRequests acts on each restart signal until ctx ends. A signal
// that brings no request (sent by hand) is a drained restart with the
// daemon's own limit.
func (d *daemonClient) watchRestartRequests(ctx context.Context, signals <-chan os.Signal, dataDir string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
		}
		req, ok, err := daemonstate.TakeRestartRequest(dataDir, time.Now())
		if err != nil {
			logging.WarnContext(ctx, logPrefix+" Could not read the owner's restart request; restarting after a drain", "error", err)
		}
		if !ok {
			req = daemonstate.RestartRequest{Drain: true}
		}
		d.ownerRestartRequested(ctx, req)
	}
}

// ownerRestartRequested starts the owner's drain, or brings a drain already
// running to the request's deadline when that is sooner. ctx is the
// runtime's: the drain ends with it.
func (d *daemonClient) ownerRestartRequested(ctx context.Context, req daemonstate.RestartRequest) {
	u := &d.upgrade
	u.restartMu.Lock()
	defer u.restartMu.Unlock()
	maxDrain, _, _, _ := u.durations()
	now := time.Now()
	deadline := now
	if req.Drain {
		window := maxDrain
		if t := time.Duration(req.TimeoutMs) * time.Millisecond; t > 0 && t < window {
			window = t
		}
		deadline = now.Add(window)
	}
	logging.InfoContext(ctx, logPrefix+" This machine's owner asked the daemon to restart",
		"request_id", req.ID, "drain", req.Drain, "deadline", deadline.UTC().Format(time.RFC3339))

	u.mu.Lock()
	if u.exited {
		u.mu.Unlock()
		return
	}
	// The guard: a drain pauses every chat with a call in flight here, so
	// starting one over other chats' running calls takes the request saying
	// so (InterruptChats). A drain already under way has paused them; a
	// request then only brings its deadline forward.
	if !u.draining && !req.InterruptChats {
		if others := d.chatCalls.others(req.FromChat); len(others) > 0 {
			u.mu.Unlock()
			d.refuseOwnerRestart(ctx, req, others)
			return
		}
	}
	u.ownerRequest = req.ID
	if !u.draining || deadline.Before(u.deadline) {
		u.deadline = deadline
	}
	u.draining = true
	start := !u.ownerDraining
	u.ownerDraining = true
	u.mu.Unlock()

	u.publish(u.ownerStatus(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING, d.runningWork(), ""))
	if start {
		go d.runOwnerRestart(ctx)
	}
}

// refuseOwnerRestart records why an owner's restart was not started: the
// chats whose running calls it would pause. The daemon keeps serving and its
// heartbeat says nothing new; only the CLI waiting on the record hears.
func (d *daemonClient) refuseOwnerRestart(ctx context.Context, req daemonstate.RestartRequest, others []daemonstate.ChatCalls) {
	calls := 0
	for _, c := range others {
		calls += c.Calls
	}
	detail := fmt.Sprintf("not restarting: %d other chat(s) have %d tool call(s) running here, which a restart pauses until it is back; "+
		"`reliant daemon restart --interrupting-chats` restarts anyway", len(others), calls)
	logging.WarnContext(ctx, logPrefix+" Refused the owner's restart: other chats have tool calls running",
		"request_id", req.ID, "from_chat", req.FromChat, "chats", len(others), "calls", calls)
	u := &d.upgrade
	u.mu.Lock()
	if u.record == nil {
		u.mu.Unlock()
		return
	}
	written := u.recordLocked(&daemonstate.Upgrade{
		State:     daemonstate.UpgradeRefused,
		RequestID: req.ID,
		Detail:    detail,
		Running:   calls,
		Chats:     others,
	})
	u.mu.Unlock()
	awaitRecord(written)
}

// ownerStatus is the status the owner's drain reports, with the current
// deadline. detail "" is the UPDATING one.
func (u *upgradeDrain) ownerStatus(state reliantv1.DaemonUpgradeState, running int, detail string) *reliantv1.DaemonUpgradeStatus {
	u.mu.Lock()
	deadline := u.deadline
	u.mu.Unlock()
	if detail == "" {
		detail = fmt.Sprintf("restarting at its owner's request (`reliant daemon restart`): new tool calls are refused and sent again after the restart; running ones may finish until %s",
			deadline.UTC().Format(time.RFC3339))
	}
	return &reliantv1.DaemonUpgradeStatus{
		State:            state,
		DeadlineUnixMs:   deadline.UnixMilli(),
		Detail:           detail,
		ToolCallsRunning: uint32(max(running, 0)),
	}
}

// runOwnerRestart waits for the running work, reports DRAINED, and exits so
// the daemon's supervisor starts it again.
func (d *daemonClient) runOwnerRestart(ctx context.Context) {
	u := &d.upgrade
	if u.onReturn != nil {
		defer u.onReturn()
	}
	onCount := func(n int) {
		u.publish(u.ownerStatus(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING, n, ""))
	}
	if !u.waitForRunning(ctx, d.runningWork, onCount) {
		return // stopped meanwhile: a stop wins over a drain
	}
	running := d.runningWork()
	detail := "drained: nothing is running; exiting so the supervisor restarts the daemon"
	if running > 0 {
		detail = fmt.Sprintf("drain deadline passed with %d tool call(s) or command(s) still running; the restart interrupts them", running)
	}
	logging.InfoContext(ctx, logPrefix+" Drained for the owner's restart; exiting to be restarted", "running", running)
	u.publish(u.ownerStatus(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED, running, detail))
	u.upgradeExit()
}
