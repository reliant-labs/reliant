// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/machinefailure"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// WaitForMachineParams is wait_for_machine's input.
type WaitForMachineParams struct {
	// TimeoutSeconds bounds THIS call, not the machine: timing out leaves
	// everything as it was and is not an error.
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"description=Maximum seconds to wait for the machine before returning a still-not-connected result (default: 1200, maximum: 1200). Timing out is not an error — call again to keep waiting."`
}

// WaitForMachineResponseMetadata is the structured half of a wait_for_machine
// result, for the UI and for tests.
type WaitForMachineResponseMetadata struct {
	// Connected: the machine is attached, so the failed call can be retried.
	Connected bool `json:"connected"`
	// State is the last state seen: connected, disconnected, starting,
	// suspended, failed, removed, or unknown when no read ever succeeded.
	State string `json:"state"`
	// WaitedMs is how long this call blocked.
	WaitedMs int64 `json:"waited_ms"`
	// TimedOut: the budget elapsed with the machine still not connected.
	TimedOut bool `json:"timed_out"`
	// StoppedEarly: cut short — preempted by a message, or interrupted.
	StoppedEarly bool `json:"stopped_early,omitempty"`
	// Degraded: connected, but the machine's daemon reports it cannot do
	// work (its process table is full) or only slowly (short of memory).
	// State stays "connected", so a reader that predates this field sees
	// what it saw before.
	Degraded bool `json:"degraded,omitempty"`
	// HealthReason is the daemon's reason while Degraded.
	HealthReason string `json:"health_reason,omitempty"`
	// WorkspaceBlocked is why the run's workspace still refuses machine
	// calls on a connected machine (WorkspaceGate) when the wait ended
	// without it clearing; empty otherwise.
	WorkspaceBlocked string `json:"workspace_blocked,omitempty"`
}

// WorkspaceGate re-checks, on the run's machine, the workspace a batch's
// machine calls run in: "" once they may run there, else why not yet. The
// tool executor hands one to wait_for_machine (WithWorkspaceGate) when it
// refused the batch's machine calls for a reason that passes by itself — the
// machine finalizing a clean-up of that workspace — so the wait waits that out
// too. Without it wait_for_machine was refused with the same message as every
// other machine call, at once, however long its timeout (obs c282a641,
// d7206984): the one tool meant for waiting could not wait.
type WorkspaceGate func(ctx context.Context) string

type workspaceGateKey struct{}

// WithWorkspaceGate returns ctx carrying gate for wait_for_machine.
func WithWorkspaceGate(ctx context.Context, gate WorkspaceGate) context.Context {
	return context.WithValue(ctx, workspaceGateKey{}, gate)
}

// WorkspaceGateFrom is the gate WithWorkspaceGate put in ctx, nil when none.
func WorkspaceGateFrom(ctx context.Context) WorkspaceGate {
	gate, _ := ctx.Value(workspaceGateKey{}).(WorkspaceGate)
	return gate
}

const (
	waitForMachineMaxTimeout = MaxBlockingToolWait

	// waitForMachinePollInterval matches preflight's cadence. The wait is
	// server-side, so this costs no model round-trips.
	waitForMachinePollInterval = 2 * time.Second

	waitForMachineDescription = `Wait for this run's machine to reconnect, then return so you can retry.

WHEN TO USE:
A machine tool (shell, view, edit, ...) just failed because the machine this run works on is not connected, or because the machine is finishing a clean-up of this run's workspace (the refusal says to call wait_for_machine). Do NOT end your turn over it, and do NOT retry the failed call in a loop — call wait_for_machine once, then retry the call that failed.

WHEN NOT TO USE:
- The tool failed for some other reason (bad arguments, a command that exited non-zero). Only a machine that is not connected is worth waiting on.
- To start, wake or restart the machine. This never does — it only watches.

HOW IT WORKS:
It checks every couple of seconds and returns the moment the machine is connected. If the budget elapses first it returns normally, saying what state the machine is in; that is not an error, and calling again keeps waiting.

If it reports that the machine was removed, or that it failed to start and stayed failed, waiting will not help: tell the user what happened and stop.

RETURNS EARLY WHEN A MESSAGE ARRIVES:
If a message arrives for you while you wait — from the user, your parent, or a sub-agent — the wait ends early so you can read it. Nothing is lost; call wait_for_machine again if you still need the machine.

If it reports that the machine is connected but cannot start processes, retrying will fail the same way and waiting will not help: free the machine (shell_list, shell_kill) or tell the user. If it reports that commands on it run slowly, stop what you no longer need and retry.

RETURNS:
- connected: true once the machine is attached — retry the call that failed, unless it says the machine cannot start processes
- otherwise its last known state (disconnected, starting, suspended, failed, removed) with what to do about it`
)

type waitForMachineTool struct {
	observer MachineObserver

	// pollInterval and timeoutUnit are the production constants unless a test
	// shrinks them; timeoutUnit is what one timeout_seconds is worth.
	pollInterval time.Duration
	timeoutUnit  time.Duration
	// failedSettle is machinefailure.Settle unless a test shrinks it.
	failedSettle time.Duration
}

// NewWaitForMachineTool returns wait_for_machine. A nil observer makes it
// report that the machine cannot be observed here rather than fail.
func NewWaitForMachineTool(observer MachineObserver) Tool {
	return NewToolWrapper[WaitForMachineParams, ToolResponse](newWaitForMachineTool(observer))
}

func newWaitForMachineTool(observer MachineObserver) *waitForMachineTool {
	return &waitForMachineTool{
		observer:     observer,
		pollInterval: waitForMachinePollInterval,
		timeoutUnit:  time.Second,
		failedSettle: machinefailure.Settle,
	}
}

func (t *waitForMachineTool) Name() string { return ToolWaitForMachine }

func (t *waitForMachineTool) Description() string { return waitForMachineDescription }

func (t *waitForMachineTool) RequiresPermission(WaitForMachineParams) (bool, error) {
	return false, nil
}

func (t *waitForMachineTool) IsReadOnly() bool { return true }

func (t *waitForMachineTool) Execute(rc *rctx.ToolContext, params WaitForMachineParams) (ToolResponse, error) {
	if nomachine.Is(rc.Context) {
		return NewTextErrorResponse(nomachine.Refusal(ToolWaitForMachine)), nil
	}
	if t.observer == nil {
		return NewTextErrorResponse("wait_for_machine is unavailable here: this run cannot observe its machine's connection."), nil
	}
	userID, ok := auth.GetUserIDFromContext(rc.Context)
	if !ok || userID == "" {
		return NewTextErrorResponse("no user in the tool context, so the machine cannot be looked up"), nil
	}

	budget := waitForMachineMaxTimeout
	if params.TimeoutSeconds > 0 {
		budget = time.Duration(params.TimeoutSeconds) * t.timeoutUnit
	}
	// Clamp rather than reject, as shell_wait does: wait as long as one call
	// allows and say "call again".
	if budget > waitForMachineMaxTimeout {
		budget = waitForMachineMaxTimeout
	}

	start := time.Now()
	deadline := start.Add(budget)
	last := "unknown"
	var lastMessage string
	// failedSince is when the current unbroken run of Failed looks began;
	// zero while the machine is not reporting Failed.
	var failedSince time.Time
	// gate, when set, keeps the wait going on a connected machine until the
	// run's workspace takes machine calls again; blocked is its last answer.
	gate := WorkspaceGateFrom(rc.Context)
	var blocked string

	for {
		status, err := t.observer.MachineStatus(rc.Context, userID)
		// A failed read is transient: keep the last state and keep waiting.
		if err == nil {
			last = stateOf(status)
			lastMessage = status.StatusMessage
			failedSince = machinefailure.RunStart(failedSince, status.Failed, time.Now())
			blocked = ""
			if resp, done := t.settled(rc.Context, gate, status, time.Since(start), failedSince, &blocked); done {
				return resp, nil
			}
		}

		if !time.Now().Before(deadline) {
			if blocked != "" {
				return workspaceStillBlocked(blocked, time.Since(start), true), nil
			}
			return t.timedOutResponse(last, lastMessage, time.Since(start)), nil
		}

		select {
		case <-rc.Done():
			return t.stoppedEarly(rc, gate, userID, last, lastMessage, failedSince, time.Since(start)), nil
		case <-time.After(t.pollInterval):
		}
	}
}

// terminalResponse answers when the look settles the wait: the machine is
// back, or it is gone for good. A Failed report settles it only once the run
// of Failed looks that began at failedSince has held for failedSettle
// (machinefailure), since the control plane reports Failed for moments it
// recovers from by itself.
func (t *waitForMachineTool) terminalResponse(status MachineStatus, waited time.Duration, failedSince time.Time) (ToolResponse, bool) {
	switch {
	case status.Connected && status.Degraded && !status.NoNewProcesses:
		// Short of memory: commands still run, slowly.
		return waitResponse(withReason(
			"The machine is connected, but commands on it run many times slower than usual, so expect a retried command to take long. "+
				"If your own background processes may be the cause, stop the ones you no longer need (shell_list, shell_kill). "+
				"Then retry the call that failed, and start no builds or test runs in parallel.",
			status.HealthReason),
			WaitForMachineResponseMetadata{Connected: true, State: "connected", WaitedMs: waited.Milliseconds(), Degraded: true, HealthReason: status.HealthReason}), true
	case status.Connected && status.Degraded:
		// Connected is not the same as able to work: on 2026-10-30 a machine
		// whose process table was full stayed attached, and agents looped
		// fail -> wait -> "connected again" -> retry 44 times (reliant#1919).
		return waitResponse(withReason(
			"The machine is connected, but it is degraded: it cannot start new processes, so a retried command will fail the same way, and waiting for the machine will not fix it. "+
				"If your own background processes may be the cause, stop the ones you no longer need (shell_list, shell_kill), then retry once. "+
				"Otherwise tell the user the machine cannot start processes and needs its processes stopped or the machine restarted; then stop.",
			status.HealthReason),
			WaitForMachineResponseMetadata{Connected: true, State: "connected", WaitedMs: waited.Milliseconds(), Degraded: true, HealthReason: status.HealthReason}), true
	case status.Connected:
		return waitResponse(fmt.Sprintf(
			"The machine is connected again (waited %s). Retry the call that failed.",
			formatWaitDuration(waited)),
			WaitForMachineResponseMetadata{Connected: true, State: "connected", WaitedMs: waited.Milliseconds()}), true
	case status.Removed:
		return waitResponse(withReason(
			"This run's machine no longer exists, so waiting will not bring it back. "+
				"Tell the user the machine was removed and that they need to connect a machine to continue; then stop.",
			status.StatusMessage),
			WaitForMachineResponseMetadata{State: "removed", WaitedMs: waited.Milliseconds()}), true
	case status.Failed && machinefailure.Believed(failedSince, time.Now(), t.failedSettle):
		return waitResponse(withReason(
			"This run's machine failed to start, so waiting will not bring it back. "+
				"Tell the user the machine failed to start and that they need to restart it or connect another; then stop.",
			status.StatusMessage),
			WaitForMachineResponseMetadata{State: "failed", WaitedMs: waited.Milliseconds()}), true
	}
	return ToolResponse{}, false
}

// settled is terminalResponse, except that a usable connected machine
// settles the wait only once gate (nil: none) passes; while it does not,
// *blocked is why.
func (t *waitForMachineTool) settled(ctx context.Context, gate WorkspaceGate, status MachineStatus, waited time.Duration, failedSince time.Time, blocked *string) (ToolResponse, bool) {
	if gate != nil && status.Connected && !status.Degraded {
		if *blocked = gate(ctx); *blocked != "" {
			return ToolResponse{}, false
		}
		return waitResponse(fmt.Sprintf(
			"The machine is connected and this run's workspace takes machine calls again (waited %s). Retry the call that failed.",
			formatWaitDuration(waited)),
			WaitForMachineResponseMetadata{Connected: true, State: "connected", WaitedMs: waited.Milliseconds()}), true
	}
	return t.terminalResponse(status, waited, failedSince)
}

// workspaceStillBlocked answers a wait that ended on a connected machine
// whose workspace still refuses machine calls: timed out, or stopped early.
func workspaceStillBlocked(blocked string, waited time.Duration, timedOut bool) ToolResponse {
	text := fmt.Sprintf("The machine is connected, but this run's workspace still refuses machine calls after %s — not an error. ", formatWaitDuration(waited)) +
		"Call wait_for_machine again to keep waiting."
	return waitResponse(withReason(text, blocked),
		WaitForMachineResponseMetadata{Connected: true, State: "connected", WaitedMs: waited.Milliseconds(), TimedOut: timedOut, StoppedEarly: !timedOut, WorkspaceBlocked: blocked})
}

func (t *waitForMachineTool) timedOutResponse(state, message string, waited time.Duration) ToolResponse {
	text := fmt.Sprintf("The machine is still not connected after %s — not an error. ", formatWaitDuration(waited)) +
		stillWaitingGuidance(state)
	return waitResponse(withReason(text, message),
		WaitForMachineResponseMetadata{State: state, WaitedMs: waited.Milliseconds(), TimedOut: true})
}

// stoppedEarly answers a wait that was cut short. It takes one last look on a
// detached, bounded context — the call's own is the one that just died — since
// the machine may have come back in the instant before, and "it is back" is the
// answer the agent was waiting for.
func (t *waitForMachineTool) stoppedEarly(rc *rctx.ToolContext, gate WorkspaceGate, userID, last, lastMessage string, failedSince time.Time, waited time.Duration) ToolResponse {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(rc.Context), stoppedEarlyCheckTimeout)
	defer cancel()

	if status, err := t.observer.MachineStatus(checkCtx, userID); err == nil {
		last = stateOf(status)
		lastMessage = status.StatusMessage
		failedSince = machinefailure.RunStart(failedSince, status.Failed, time.Now())
		var blocked string
		if resp, done := t.settled(checkCtx, gate, status, waited, failedSince, &blocked); done {
			return resp
		}
		if blocked != "" {
			return workspaceStillBlocked(blocked, waited, false)
		}
	}

	text := fmt.Sprintf("Stopped waiting for the machine after %s; it is still not connected. ", formatWaitDuration(waited)) +
		"Call wait_for_machine again if you still need it."
	return waitResponse(withReason(text, lastMessage),
		WaitForMachineResponseMetadata{State: last, WaitedMs: waited.Milliseconds(), StoppedEarly: true})
}

func stateOf(s MachineStatus) string {
	switch {
	case s.Connected:
		return "connected"
	case s.Removed:
		return "removed"
	case s.Failed:
		return "failed"
	case s.Suspended:
		return "suspended"
	case s.Starting:
		return "starting"
	}
	return "disconnected"
}

func stillWaitingGuidance(state string) string {
	switch state {
	case "suspended":
		return "The machine is asleep, and this run cannot wake it — the user can start it from the machines page or by sending a message. " +
			"Tell the user the machine is asleep and that you are waiting on it; call wait_for_machine again to keep waiting, or end your turn if the rest of your work does not need it."
	case "starting":
		return "The machine is on its way up. Call wait_for_machine again to keep waiting."
	case "disconnected":
		return "The machine may be restarting or reconnecting. Call wait_for_machine again to keep waiting."
	case "failed":
		return "The machine reported that it failed to start, which the control plane often recovers from by itself within a minute or two. " +
			"Call wait_for_machine again to keep waiting; it says so if the failure holds."
	}
	return "Its state could not be read just now. Call wait_for_machine again to keep waiting."
}

func withReason(text, message string) string {
	if message = strings.TrimSpace(message); message == "" {
		return text
	}
	return text + "\n\nStatus: " + message
}

func waitResponse(text string, metadata WaitForMachineResponseMetadata) ToolResponse {
	return WithResponseMetadata(NewTextResponse(text), metadata)
}
