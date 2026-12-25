// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// scriptedDaemon stands in for the machine running a background process. Each
// ListProcesses call advances a step, so a test can say "running, running, then
// exited" without sleeping for real time.
type scriptedDaemon struct {
	daemon.Client

	mu     sync.Mutex
	steps  []*daemon.ProcessInfo
	calls  int
	output string
	// listErrAfter injects a transient listing failure at step N (-1 = never),
	// so the retry path can be exercised.
	listErrAfter int
	// touched records the process ids agent use was reported for.
	touched []string
}

func (d *scriptedDaemon) ListProcesses(_ context.Context) ([]*daemon.ProcessInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	step := d.calls
	d.calls++

	if d.listErrAfter >= 0 && step == d.listErrAfter {
		return nil, fmt.Errorf("transient daemon listing failure")
	}
	if step >= len(d.steps) {
		step = len(d.steps) - 1
	}
	if d.steps[step] == nil {
		return []*daemon.ProcessInfo{}, nil
	}
	return []*daemon.ProcessInfo{d.steps[step]}, nil
}

func (d *scriptedDaemon) GetProcessOutput(_ context.Context, _ string, _ *daemon.OutputOpts) (*daemon.ProcessOutput, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &daemon.ProcessOutput{Output: d.output, TotalBytes: len(d.output)}, nil
}

func (d *scriptedDaemon) TouchProcesses(_ context.Context, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.touched = append(d.touched, ids...)
	return nil
}

func (d *scriptedDaemon) listCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func running(id string) *daemon.ProcessInfo {
	return &daemon.ProcessInfo{ID: id, Command: "npm test", Status: "running", StartTime: time.Now()}
}

func exited(id string, code int) *daemon.ProcessInfo {
	now := time.Now()
	return &daemon.ProcessInfo{
		ID: id, Command: "npm test", Status: "completed",
		ExitCode: &code, StartTime: now, EndTime: &now,
	}
}

func waitCtx(t *testing.T, d daemon.Client) *rctx.ToolContext {
	t.Helper()
	return &rctx.ToolContext{
		Daemon:   d,
		Context:  context.Background(),
		ChatID:   "chat-1",
		Worktree: &rctx.WorktreeInfo{Path: t.TempDir()},
	}
}

func runWait(t *testing.T, d daemon.Client, params ShellWaitParams) (ToolResponse, ShellWaitResponseMetadata) {
	t.Helper()
	resp, err := (&shellWaitTool{}).Execute(waitCtx(t, d), params)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var meta ShellWaitResponseMetadata
	if resp.Metadata != "" {
		if err := json.Unmarshal([]byte(resp.Metadata), &meta); err != nil {
			t.Fatalf("unmarshal metadata %q: %v", resp.Metadata, err)
		}
	}
	return resp, meta
}

// A process that has already finished must return immediately with its exit
// code — the whole point is that waiting costs no model round-trips.
func TestShellWait_ReturnsExitCodeWhenProcessExits(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{running("p1"), running("p1"), exited("p1", 0)},
		output:       "ok 42 tests passed",
		listErrAfter: -1,
	}

	resp, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1"})

	if !meta.HasExited {
		t.Error("has_exited must be true once the process is done")
	}
	if meta.TimedOut {
		t.Error("a process that exited did not time out")
	}
	if meta.ExitCode == nil || *meta.ExitCode != 0 {
		t.Errorf("exit code = %v, want 0", meta.ExitCode)
	}
	// The exit code alone usually is not the answer — a failing suite needs its
	// output. Returning it here is what removes the follow-up shell_output call.
	if !strings.Contains(resp.Content, "42 tests passed") {
		t.Errorf("output tail must accompany the exit code, got: %s", resp.Content)
	}
	if d.listCalls() < 3 {
		t.Errorf("expected polling until exit, got %d list calls", d.listCalls())
	}
}

// A still-running process is NOT an error. Returning one would teach the model
// that a slow build failed, which is the opposite of what happened.
func TestShellWait_TimeoutIsNotAnError(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{running("p1")},
		listErrAfter: -1,
	}

	resp, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1", TimeoutSeconds: 1})

	if resp.IsError {
		t.Error("a still-running process must not be reported as a tool error")
	}
	if !meta.TimedOut {
		t.Error("timed_out must be true when the budget elapses")
	}
	if meta.HasExited {
		t.Error("has_exited must be false — the process is still going")
	}
	if meta.ExitCode != nil {
		t.Errorf("no exit code exists yet, got %v", meta.ExitCode)
	}
	// The model has to know the process survived and that calling again is the
	// move; without this it may assume the wait killed it or that it failed.
	if !strings.Contains(resp.Content, "STILL RUNNING") || !strings.Contains(resp.Content, "not been killed") {
		t.Errorf("must say the process is alive and untouched, got: %s", resp.Content)
	}
	if !strings.Contains(resp.Content, "shell_wait again") {
		t.Errorf("must name the next action, got: %s", resp.Content)
	}
}

// A bad process id must fail fast. Blocking the full budget and then saying
// "not found" wastes exactly the time this tool exists to save.
func TestShellWait_UnknownProcessFailsFast(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{steps: []*daemon.ProcessInfo{nil}, listErrAfter: -1}

	start := time.Now()
	resp, err := (&shellWaitTool{}).Execute(waitCtx(t, d), ShellWaitParams{ProcessID: "nope"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	elapsed := time.Since(start)

	if !resp.IsError {
		t.Error("an unknown process id is a real error — nothing will ever arrive")
	}
	if elapsed > 30*time.Second {
		t.Errorf("took %s to reject an unknown id; must not consume the wait budget", elapsed)
	}
	if !strings.Contains(resp.Content, "shell_list") {
		t.Errorf("must point at how to find valid ids, got: %s", resp.Content)
	}
}

// The budget cannot exceed what one tool call is allowed to take: the
// tool-execution context cancels every call at 5 minutes, so a wait that tried
// to outlast it would be killed mid-flight and report a hard timeout — the very
// failure `sleep 300` produced.
func TestShellWait_ClampsTimeoutBelowToolCeiling(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{steps: []*daemon.ProcessInfo{exited("p1", 0)}, listErrAfter: -1}

	// Ask for an hour; the call must still return promptly.
	_, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1", TimeoutSeconds: 3600})
	if !meta.HasExited {
		t.Error("an already-exited process must be reported immediately")
	}

	// The invariant is relative, not a fixed number: whatever the ceiling is,
	// the max wait must stay under it so the tool answers "still running,
	// call again" instead of being cancelled mid-flight. Comparing against
	// the constant keeps the two from drifting apart the next time either
	// moves — this assertion previously hard-coded 5m and broke when the
	// ceiling was raised for long builds.
	// The invariant is relative, not a fixed number. toolexec.DefaultToolTimeout
	// is derived from MaxBlockingToolWait by adding headroom, and toolexec
	// imports this package, so the check is stated from this side: the wait
	// budget must equal the shared maximum, and the executor's ceiling adds to
	// it. This previously hard-coded 5m and broke when the ceiling was raised.
	if shellWaitMaxTimeout != MaxBlockingToolWait {
		t.Errorf("max wait %s must be the shared blocking-tool maximum %s, or the executor ceiling derived from it no longer leaves headroom",
			shellWaitMaxTimeout, MaxBlockingToolWait)
	}
}

// A transient listing failure must not abandon a wait that may be nearly done.
func TestShellWait_SurvivesTransientListingFailure(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{running("p1"), running("p1"), exited("p1", 3)},
		output:       "FAILED",
		listErrAfter: 1, // fail the first refresh, then recover
	}

	_, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1", TimeoutSeconds: 10})

	if !meta.HasExited {
		t.Error("a transient listing error must not end the wait")
	}
	if meta.ExitCode == nil || *meta.ExitCode != 3 {
		t.Errorf("exit code = %v, want 3 — the real result must survive the blip", meta.ExitCode)
	}
}

// Cancelling the surrounding tool call must stop the loop rather than keep
// polling a daemon for a result nobody is waiting on.
func TestShellWait_StopsWhenToolCallCancelled(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{steps: []*daemon.ProcessInfo{running("p1")}, listErrAfter: -1}

	ctx, cancel := context.WithCancel(context.Background())
	tc := &rctx.ToolContext{
		Daemon:   d,
		Context:  ctx,
		ChatID:   "chat-1",
		Worktree: &rctx.WorktreeInfo{Path: t.TempDir()},
	}

	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	resp, err := (&shellWaitTool{}).Execute(tc, ShellWaitParams{ProcessID: "p1", TimeoutSeconds: 240})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	elapsed := time.Since(start)

	if elapsed > 5*time.Second {
		t.Errorf("kept polling for %s after cancellation", elapsed)
	}
	if resp.IsError {
		t.Error("cancellation should report the last known state, not an error")
	}
}

// cutShortWait runs a wait whose context ends after delay — what a preemption
// (a message arrived for the agent) or an interrupt looks like from inside the
// tool.
func cutShortWait(t *testing.T, d daemon.Client, delay time.Duration) (ToolResponse, ShellWaitResponseMetadata) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tc := &rctx.ToolContext{
		Daemon:   d,
		Context:  ctx,
		ChatID:   "chat-1",
		Worktree: &rctx.WorktreeInfo{Path: t.TempDir()},
	}
	time.AfterFunc(delay, cancel)

	resp, err := (&shellWaitTool{}).Execute(tc, ShellWaitParams{ProcessID: "p1", TimeoutSeconds: 240})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var meta ShellWaitResponseMetadata
	if err := json.Unmarshal([]byte(resp.Metadata), &meta); err != nil {
		t.Fatalf("metadata: %v", err)
	}
	return resp, meta
}

// A wait cut short says so, and says the process is untouched — not that its
// budget ran out, which is what it used to claim.
func TestShellWait_CutShortSaysItStoppedEarly(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{steps: []*daemon.ProcessInfo{running("p1")}, listErrAfter: -1}

	resp, meta := cutShortWait(t, d, 200*time.Millisecond)

	if resp.IsError {
		t.Fatalf("a wait cut short is not an error: %s", resp.Content)
	}
	if !meta.StoppedEarly || meta.TimedOut || meta.HasExited {
		t.Errorf("metadata = %+v, want stopped_early and neither timed_out nor has_exited", meta)
	}
	for _, want := range []string{"Stopped waiting", "has not been killed", "Call shell_wait again"} {
		if !strings.Contains(resp.Content, want) {
			t.Errorf("content missing %q:\n%s", want, resp.Content)
		}
	}
}

// A wait cut short in the instant the process exited reports the exit. "Still
// running, call again" would be false, and would cost the agent a turn to
// learn what this call already knew.
func TestShellWait_CutShortReportsAnExitThatJustHappened(t *testing.T) {
	t.Parallel()
	// The first listing is the pre-wait check; the second is the last look
	// the cut-short wait takes, 200ms in — before the 500ms poll would have.
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{running("p1"), exited("p1", 0)},
		output:       "ok\n",
		listErrAfter: -1,
	}

	resp, meta := cutShortWait(t, d, 200*time.Millisecond)

	if resp.IsError {
		t.Fatalf("unexpected error: %s", resp.Content)
	}
	if !meta.HasExited || meta.ExitCode == nil || *meta.ExitCode != 0 {
		t.Errorf("metadata = %+v, want the exit the last look found", meta)
	}
	if !strings.Contains(resp.Content, "exit code: 0") {
		t.Errorf("content should report the exit:\n%s", resp.Content)
	}
}

// ranFor is a process record that exited endedAgo ago after running for ran,
// stamped by the daemon's clock as a real record is.
func ranFor(id string, code int, ran, endedAgo time.Duration) *daemon.ProcessInfo {
	end := time.Now().Add(-endedAgo)
	return &daemon.ProcessInfo{
		ID: id, Command: "reliant forge generate", Status: "completed",
		ExitCode: &code, StartTime: end.Add(-ran), EndTime: &end,
	}
}

// A wait on a process that had already exited must report how long the process
// ran, not how long this call waited (none of it): "completed after 0ms" for a
// multi-minute forge generate sent an agent to second-guess a finished build
// (agent report cc1d8b03).
func TestShellWait_AlreadyExitedReportsRunTimeNotWait(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{ranFor("p1", 0, 6*time.Minute+22*time.Second, time.Minute)},
		listErrAfter: -1,
	}

	resp, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1"})

	if !strings.Contains(resp.Content, "completed after running 6m22s (exit code: 0)") {
		t.Errorf("must report the process's run time, got: %s", resp.Content)
	}
	if !strings.Contains(resp.Content, "already exited before this wait began") {
		t.Errorf("must say the wait saw none of the run, got: %s", resp.Content)
	}
	if strings.Contains(resp.Content, "0ms") {
		t.Errorf("must not present the zero wait as a duration, got: %s", resp.Content)
	}
	if !meta.ExitedBeforeWait {
		t.Error("exited_before_wait must be true")
	}
	if want := (6*time.Minute + 22*time.Second).Milliseconds(); meta.RanMs != want {
		t.Errorf("ran_ms = %d, want %d", meta.RanMs, want)
	}
	if meta.WaitedMs != 0 {
		t.Errorf("waited_ms = %d, want 0 for a process already done", meta.WaitedMs)
	}
	if d.listCalls() != 1 {
		t.Errorf("an exited process needs one look, got %d list calls", d.listCalls())
	}
}

// A wait that began after the process started saw only the tail of the run:
// the headline duration is still the whole run (heavy-slot queueing included),
// with the wait reported beside it.
func TestShellWait_ExitDuringWaitReportsRunTimeAndWait(t *testing.T) {
	t.Parallel()
	start := time.Now().Add(-2 * time.Minute)
	code := 0
	d := &scriptedDaemon{
		steps:        []*daemon.ProcessInfo{{ID: "p1", Command: "task test", Status: "running", StartTime: start}},
		listErrAfter: -1,
	}
	end := start.Add(2*time.Minute + 9*time.Second)
	d.steps = append(d.steps, &daemon.ProcessInfo{
		ID: "p1", Command: "task test", Status: "completed", ExitCode: &code, StartTime: start, EndTime: &end,
	})

	resp, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1"})

	if !strings.Contains(resp.Content, "completed after running 2m9s (exit code: 0); waited ") {
		t.Errorf("must report the run time and the wait separately, got: %s", resp.Content)
	}
	if meta.ExitedBeforeWait {
		t.Error("exited_before_wait must be false: the wait saw the exit")
	}
	if meta.RanMs != (2*time.Minute + 9*time.Second).Milliseconds() {
		t.Errorf("ran_ms = %d, want 129000", meta.RanMs)
	}
	if meta.WaitedMs <= 0 || meta.WaitedMs >= meta.RanMs {
		t.Errorf("waited_ms = %d, want the part of the run this call saw", meta.WaitedMs)
	}
}

// A record with no end time (stale, restored after a daemon restart) has no
// run time to report; the answer must not invent one.
func TestShellWait_NoEndTimeReportsNoRunTime(t *testing.T) {
	t.Parallel()
	d := &scriptedDaemon{
		steps: []*daemon.ProcessInfo{{
			ID: "p1", Command: "task test", Status: "stale", StartTime: time.Now().Add(-time.Hour),
		}},
		listErrAfter: -1,
	}

	resp, meta := runWait(t, d, ShellWaitParams{ProcessID: "p1"})

	if !strings.Contains(resp.Content, "Process p1 stale (exit code: unknown); it had already exited before this wait began") {
		t.Errorf("unexpected answer for a stale record: %s", resp.Content)
	}
	if meta.RanMs != 0 {
		t.Errorf("ran_ms = %d, want 0 with no end time", meta.RanMs)
	}
}
