// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type ShellWaitParams struct {
	ProcessID string `json:"process_id" jsonschema:"required,description=The ID of the background process to wait for"`
	// TimeoutSeconds is how long to block before returning "still running".
	// It is a bound on THIS call, not a deadline for the process: timing out
	// leaves the process alive and is not an error.
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"description=Maximum seconds to block before returning a still-running result (default: 1200, maximum: 1200). Timing out does NOT kill the process — call again to keep waiting."`
	// TailLines controls how much of the finished process's output comes back
	// with the exit code, so the common case needs no follow-up shell_output.
	TailLines int `json:"tail_lines,omitempty" jsonschema:"description=Lines of output to return when the process exits (default: 50, 0 for none). Use shell_output for the full log or for regex filtering."`
}

type ShellWaitResponseMetadata struct {
	ProcessID string `json:"process_id"`
	Status    string `json:"status"`
	Command   string `json:"command"`
	HasExited bool   `json:"has_exited"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	// WaitedMs is how long this call blocked, so a caller can tell a process
	// that finished immediately from one that took the whole budget.
	WaitedMs int64 `json:"waited_ms"`
	// RanMs is how long the process itself ran, start to exit, by the
	// daemon's clock: the run time, where WaitedMs is only the part of it
	// this call saw. Zero when the record has no end time (a stale record)
	// or the process has not exited.
	RanMs int64 `json:"ran_ms,omitempty"`
	// ExitedBeforeWait reports that the process had already exited when this
	// call first looked, so WaitedMs says nothing about how long it ran.
	ExitedBeforeWait bool `json:"exited_before_wait,omitempty"`
	// TimedOut reports that the budget elapsed with the process still running.
	// Distinct from an error: the process is fine and the call can be repeated.
	TimedOut bool `json:"timed_out"`
	// StoppedEarly reports that the call was cut short before its budget —
	// preempted by a message for the agent, or interrupted — with the process
	// still running. Like TimedOut, not an error.
	StoppedEarly bool `json:"stopped_early,omitempty"`
}

type shellWaitTool struct{}

// MaxBlockingToolWait is the longest a single blocking tool call may park.
// toolexec.DefaultToolTimeout is derived from it, adding headroom so the
// tool returns its own "still running" answer before the executor cancels it.
const MaxBlockingToolWait = 20 * time.Minute

const (
	ShellWaitToolName = "shell_wait"

	// shellWaitDefaultTimeout is the default block budget.
	//
	// The tool-execution context cancels every tool call at
	// toolexec.DefaultToolTimeout, which is DERIVED from this value (it adds a
	// minute of headroom) so the two can never drift into the configuration
	// where the ceiling fires first. That headroom is what lets this tool
	// write a real answer — "still running, call again" — instead of being
	// cancelled mid-flight and surfacing as a hard timeout error, which is
	// exactly the failure `sleep 300` produced.
	//
	// 4 minutes was too short for the builds and test suites this tool exists
	// to wait on: a 10-minute suite cost three round-trips of pure waiting,
	// which is the polling cost shell_wait was built to remove.
	shellWaitDefaultTimeout = MaxBlockingToolWait
	shellWaitMaxTimeout     = MaxBlockingToolWait

	// shellWaitPollInterval trades responsiveness against daemon chatter. The
	// wait is server-side, so this costs no model round-trips: it is a loop in
	// one tool call, not one call per poll.
	shellWaitPollInterval = 500 * time.Millisecond

	shellWaitDefaultTailLines = 50

	// stoppedEarlyCheckTimeout bounds the one last look a cut-short wait takes
	// before answering. The call's own context is already dead by then.
	stoppedEarlyCheckTimeout = 5 * time.Second

	shellWaitDescription = `Block until a background process exits, then return its exit code and recent output.

Use it whenever the next thing you do depends on a background process (a build, a test
suite, an install) being done. Never wait with a sleep command (` + "`sleep 300; tail log`" + `):
it occupies a whole turn, often exceeds the tool timeout and loses the wait. Polling
shell_output spends a model round-trip per check. Not for a server you never expect
to exit, or for progress so far — use shell_output.

1. Start the work with run_in_background: true.
2. Do any useful work that does not depend on the result meanwhile.
3. shell_wait(process_id="<id>").

RETURNS: the exit code and the last tail_lines lines of output (default 50), so a
passing build or a failing test usually needs no follow-up call. Use shell_output for
the full log.

TIMEOUTS ARE NOT FAILURES: if the process is still running when the budget elapses,
this returns timed_out: true with the process untouched; call shell_wait again (a very
long build may need several). It never kills the process — use shell_kill for that.
If a message arrives for you (user, parent or sub-agent), the wait ends early so you
can read it; the process keeps running, and you call shell_wait again to keep waiting.`
)

func NewShellWaitTool() Tool {
	tool := &shellWaitTool{}
	return NewToolWrapper[ShellWaitParams, ToolResponse](tool)
}

func (b *shellWaitTool) Name() string {
	return ShellWaitToolName
}

func (b *shellWaitTool) Description() string {
	return shellWaitDescription
}

func (b *shellWaitTool) RequiresPermission(params ShellWaitParams) (bool, error) {
	// Waiting observes a process that is already running; it starts nothing and
	// changes nothing. Read-only, like shell_output.
	return false, nil
}

func (b *shellWaitTool) Execute(rctx *rctx.ToolContext, params ShellWaitParams) (ToolResponse, error) {
	if rctx.Daemon == nil {
		return NewTextErrorResponse("command execution requires a connected daemon"), nil
	}
	if params.ProcessID == "" {
		return NewTextErrorResponse("process_id is required"), nil
	}

	budget := shellWaitDefaultTimeout
	if params.TimeoutSeconds > 0 {
		budget = time.Duration(params.TimeoutSeconds) * time.Second
		if budget > shellWaitMaxTimeout {
			// Clamp rather than reject: the caller wants to wait longer, and
			// the right answer is to wait as long as one call allows and tell
			// them to call again — not to fail and make them guess a number.
			budget = shellWaitMaxTimeout
		}
	}

	tailLines := shellWaitDefaultTailLines
	if params.TailLines != 0 {
		tailLines = params.TailLines
	}
	if tailLines < 0 {
		tailLines = 0
	}

	// Confirm the process exists before committing to a long block. Blocking
	// the full budget on a typo'd id, only to report "not found", wastes
	// exactly the time this tool exists to save.
	proc, err := findProcess(rctx, params.ProcessID)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list processes: %v", err)), nil
	}
	if proc == nil {
		return NewTextErrorResponse(fmt.Sprintf(
			"No process with ID %q. Use shell_list to see processes in this workspace.", params.ProcessID)), nil
	}

	// Waiting on a process is using it, at both ends of the wait: not idle,
	// so not reaped.
	touchProcesses(rctx, proc.ID)
	defer touchProcesses(rctx, proc.ID)

	// A wait the daemon was in when it updated itself goes on for what is left.
	now := time.Now()
	start := daemon.CallStarted(rctx.Context, now)
	deadline := start.Add(budget)

	if proc.Status != "running" && !start.Before(now) {
		return b.exitedResponse(rctx, proc, tailLines, 0, true)
	}
	daemon.MarkWaiting(rctx.Context)

	for {
		if proc.Status != "running" {
			return b.exitedResponse(rctx, proc, tailLines, time.Since(start), false)
		}

		if time.Now().After(deadline) {
			return b.stillRunningResponse(proc, time.Since(start))
		}

		// Honour cancellation of the surrounding tool call. Without this the
		// loop would keep polling a daemon for a call nobody is waiting on.
		select {
		case <-rctx.Done():
			return b.stoppedEarly(rctx, proc, tailLines, time.Since(start))
		case <-time.After(shellWaitPollInterval):
		}

		refreshed, refreshErr := findProcess(rctx, params.ProcessID)
		if refreshErr != nil {
			// A transient listing failure is not a reason to abandon a wait
			// that may be nearly done; keep the last known state and retry.
			continue
		}
		if refreshed == nil {
			// The process disappeared from the list (e.g. reaped). Report what
			// was last known rather than claiming it is still running.
			return b.vanishedResponse(proc, time.Since(start))
		}
		proc = refreshed
	}
}

// exitedResponse answers a wait on a process that has exited. The headline
// duration is the process's own run time (start to exit, by the daemon's
// clock), never this call's wait: a wait that began after the process started,
// or after it had already exited, saw only part of the run, or none of it.
func (b *shellWaitTool) exitedResponse(rctx *rctx.ToolContext, proc *daemon.ProcessInfo, tailLines int, waited time.Duration, exitedBeforeWait bool) (ToolResponse, error) {
	exitCodeStr := "unknown"
	if proc.ExitCode != nil {
		exitCodeStr = fmt.Sprintf("%d", *proc.ExitCode)
	}

	ran, ranKnown := processRunTime(proc)
	var output string
	switch {
	case ranKnown:
		output = fmt.Sprintf("Process %s %s after running %s (exit code: %s)",
			proc.ID, proc.Status, formatWaitDuration(ran), exitCodeStr)
	default:
		output = fmt.Sprintf("Process %s %s (exit code: %s)", proc.ID, proc.Status, exitCodeStr)
	}
	if exitedBeforeWait {
		output += "; it had already exited before this wait began"
	} else {
		output += fmt.Sprintf("; waited %s", formatWaitDuration(waited))
	}
	output += fmt.Sprintf("\nCommand: %s", proc.Command)

	if tailLines > 0 {
		procOutput, err := rctx.Daemon.GetProcessOutput(rctx.Context, proc.ID, &daemon.OutputOpts{
			TailLines: tailLines,
		})
		if err == nil && procOutput != nil && procOutput.Output != "" {
			output += fmt.Sprintf("\n\n=== LAST %d LINES ===\n%s", tailLines, procOutput.Output)
		} else if err == nil {
			output += "\n\n(no output)"
		}
	}

	metadata := ShellWaitResponseMetadata{
		ProcessID: proc.ID,
		Status:    proc.Status,
		Command:   proc.Command,
		HasExited: true,
		ExitCode:  proc.ExitCode,
		WaitedMs:  waited.Milliseconds(),

		RanMs:            ran.Milliseconds(),
		ExitedBeforeWait: exitedBeforeWait,
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// processRunTime is how long an exited process ran, from its start to its exit.
// Both ends come from the daemon's clock, so skew against this server's clock
// cannot distort it. ok is false when the record lacks either end (a stale
// record restored after a daemon restart has no end time).
func processRunTime(proc *daemon.ProcessInfo) (time.Duration, bool) {
	if proc.StartTime.IsZero() || proc.EndTime == nil || proc.EndTime.Before(proc.StartTime) {
		return 0, false
	}
	return proc.EndTime.Sub(proc.StartTime), true
}

// stillRunningResponse is a SUCCESSFUL result, not an error: the process is
// healthy and the only news is that it is not done yet. Returning an error here
// would train the model to treat a slow build as a failure.
func (b *shellWaitTool) stillRunningResponse(proc *daemon.ProcessInfo, waited time.Duration) (ToolResponse, error) {
	output := fmt.Sprintf(
		"Process %s is STILL RUNNING after %s — not an error, and it has not been killed.\nCommand: %s\n\nCall shell_wait again to keep waiting, or shell_output to see progress so far.",
		proc.ID, formatWaitDuration(waited), proc.Command)

	metadata := ShellWaitResponseMetadata{
		ProcessID: proc.ID,
		Status:    proc.Status,
		Command:   proc.Command,
		HasExited: false,
		WaitedMs:  waited.Milliseconds(),
		TimedOut:  true,
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// stoppedEarly answers a wait that was cut short — preempted by a message for
// the agent (ToolDefinition.Preemptable), or interrupted. It takes one last look
// first: the process may have exited in the instant before, and "it finished,
// exit 0" is the answer the agent was waiting for, where "still running, call
// again" would cost it a turn to learn the same thing.
//
// The look runs on a detached, bounded context, because the call's own context
// is the one that just died.
func (b *shellWaitTool) stoppedEarly(rctx *rctx.ToolContext, proc *daemon.ProcessInfo, tailLines int, waited time.Duration) (ToolResponse, error) {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(rctx.Context), stoppedEarlyCheckTimeout)
	defer cancel()
	settle := rctx.WithContext(checkCtx)

	if latest, err := findProcess(settle, proc.ID); err == nil {
		switch {
		case latest == nil:
			return b.vanishedResponse(proc, waited)
		case latest.Status != "running":
			return b.exitedResponse(settle, latest, tailLines, waited, false)
		}
	}

	output := fmt.Sprintf(
		"Stopped waiting on process %s after %s. It is STILL RUNNING and has not been killed.\nCommand: %s\n\nCall shell_wait again to keep waiting, or shell_output to see progress so far.",
		proc.ID, formatWaitDuration(waited), proc.Command)

	metadata := ShellWaitResponseMetadata{
		ProcessID:    proc.ID,
		Status:       proc.Status,
		Command:      proc.Command,
		HasExited:    false,
		WaitedMs:     waited.Milliseconds(),
		StoppedEarly: true,
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

func (b *shellWaitTool) vanishedResponse(proc *daemon.ProcessInfo, waited time.Duration) (ToolResponse, error) {
	output := fmt.Sprintf(
		"Process %s is no longer listed after %s; it ended and its record was removed, so no exit code is available.\nCommand: %s",
		proc.ID, formatWaitDuration(waited), proc.Command)

	metadata := ShellWaitResponseMetadata{
		ProcessID: proc.ID,
		Status:    "unknown",
		Command:   proc.Command,
		HasExited: true,
		WaitedMs:  waited.Milliseconds(),
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// findProcess returns the process with the given id, or nil when no such
// process is listed. A nil result is not an error: "not listed" is a real
// answer, distinct from "the listing failed", and the two must go different
// ways at every call site.
func findProcess(rctx *rctx.ToolContext, processID string) (*daemon.ProcessInfo, error) {
	processes, err := rctx.Daemon.ListProcesses(rctx.Context)
	if err != nil {
		return nil, err
	}
	for _, p := range processes {
		if p != nil && p.ID == processID {
			return p, nil
		}
	}
	return nil, nil
}

func formatWaitDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}
