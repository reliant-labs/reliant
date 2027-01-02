// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errclass"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinefailure"
	"github.com/reliant-labs/reliant/internal/toolexec"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// PreflightDaemonCheckInput is the input for the preflight daemon check activity.
type PreflightDaemonCheckInput struct {
	ChatID string `json:"chat_id" reliant:"-"`
	// DaemonSelector is the run's selector; Session marks the chat's pin,
	// which yields to the chat's workspace owner as it does for tools.
	DaemonSelector *activitytypes.DaemonSelector `json:"daemon_selector,omitempty"`
	// WaitSeconds is how long this execution may wait for an offline daemon to
	// attach after waking it. 0 is a single check.
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// Final marks the last slice of the workflow's wait budget: if the daemon is
	// still down when it ends, the check fails instead of reporting Waiting.
	Final bool `json:"final,omitempty"`
	// WaitBudgetSeconds is the workflow's whole wait budget, passed so the
	// terminal error can name it. The workflow owns the number; this is only
	// how the message learns it.
	WaitBudgetSeconds int `json:"wait_budget_seconds,omitempty"`
	// RunResume marks a run that continues an earlier one (continue-as-new,
	// or a resume of an interrupted run) rather than one a send or a trigger
	// just started. Its machine may have gone to sleep while the predecessor
	// was held, and the session token it carries may be hours old, so it
	// wakes the machine the way any resuming run does (toolexec.RunWaker).
	RunResume bool `json:"run_resume,omitempty"`
	// FailedSince is the start of the unbroken run of Failed reports the
	// workflow's earlier slices saw (the previous slice's output), nil when
	// the last one saw none. A Failed report ends the wait only once it has
	// held for machinefailure.Settle, and a slice is shorter than that, so
	// the workflow carries the run from slice to slice.
	FailedSince *time.Time `json:"failed_since,omitempty"`
	// UserJWT is the session the run holds, "" for none: what an unattended run
	// wakes its machine with, after its trigger's own token (withWakeSession).
	UserJWT string `json:"user_jwt,omitempty"`
}

// PreflightDaemonCheckOutput is the output of the preflight daemon check.
type PreflightDaemonCheckOutput struct {
	DaemonAvailable bool   `json:"daemon_available"`
	DaemonID        string `json:"daemon_id,omitempty"`
	// Waiting is true when the daemon exists but has not attached yet; the
	// workflow schedules another slice.
	Waiting bool `json:"waiting,omitempty"`
	// FailedSince, on a Waiting slice, is the start of the machine's current
	// run of Failed reports, which the workflow passes to the next slice; nil
	// when the machine is not reporting Failed.
	FailedSince *time.Time `json:"failed_since,omitempty"`
	// WithoutMachine is true when a paused run goes on although its machine is
	// not up (whilePaused): its first machine step has to wake it.
	WithoutMachine bool `json:"without_machine,omitempty"`
}

// PreflightDaemonCheckActivity checks if a daemon is available before workflow execution.
// This fails fast with a clear error message if a daemon is required but not available.
type PreflightDaemonCheckActivity struct {
	repo         PreflightDaemonCheckStore
	triggers     AttendanceTriggers
	rows         WorkspaceRows
	toolExecutor toolexec.ToolExecutor
	// runs reads whether the run is paused (WithRuns); nil is never.
	runs WorkflowLoader
	// pollInterval is how often a waiting slice re-checks the daemon; zero
	// means preflightPollInterval. Tests shrink it.
	pollInterval time.Duration
	// failedSettle is how long a Failed report must hold before the wait
	// believes it; zero means machinefailure.Settle. Tests shrink it.
	failedSettle time.Duration
	// chatProjects lists the chat's attached projects (runMayUseMachine).
	chatProjects ChatProjectLister
}

const preflightPollInterval = 2 * time.Second

// NewPreflightDaemonCheckActivity creates a new PreflightDaemonCheckActivity.
func NewPreflightDaemonCheckActivity(repo PreflightDaemonCheckStore, triggers AttendanceTriggers, rows WorkspaceRows, toolExecutor toolexec.ToolExecutor) *PreflightDaemonCheckActivity {
	return &PreflightDaemonCheckActivity{
		repo:         repo,
		triggers:     triggers,
		rows:         rows,
		toolExecutor: toolExecutor,
	}
}

// WithRuns lets the check hold back while its run is paused (whilePaused).
func (a *PreflightDaemonCheckActivity) WithRuns(runs WorkflowLoader) *PreflightDaemonCheckActivity {
	a.runs = runs
	return a
}

// WithChatProjects lets the check see the chat's attached projects.
func (a *PreflightDaemonCheckActivity) WithChatProjects(l ChatProjectLister) *PreflightDaemonCheckActivity {
	a.chatProjects = l
	return a
}

func (a *PreflightDaemonCheckActivity) Name() string {
	return "PreflightDaemonCheck"
}

func (a *PreflightDaemonCheckActivity) DisplayName() string {
	return "Preflight Daemon Check"
}

func (a *PreflightDaemonCheckActivity) Description() string {
	return "Check if a daemon is available for tool execution"
}

func (a *PreflightDaemonCheckActivity) Category() schema.ActivityCategory {
	return schema.CategoryUtility
}

// PreflightDaemonCheckFailedErrType is the Temporal error type of every
// verdict PreflightDaemonCheck reaches itself (preflightVerdict). Each is
// non-retryable.
const PreflightDaemonCheckFailedErrType = "PreflightDaemonCheckFailed"

// preflightVerdict marks a failure the check decided — the machine is gone,
// its wake was refused, it never came up, or this worker cannot route to
// daemons at all — as non-retryable.
//
// The workflow dispatches the check with a short retry ladder, so that one
// lost heartbeat (a worker restarting mid-slice) does not fail the user's run
// (obs 5a36f26f, "[Workflow Runtime] TimeoutError"). A verdict must not ride
// that ladder: retried, it is the same error card three times, and terminal
// has already queued the message for the machine. Every other failure — a
// read of the chat or project that failed, a database that did not answer —
// is left to classifyError, as every activity's is: a database outage stays
// retryable, a missing row is terminal.
func preflightVerdict(err error) error {
	return temporal.NewApplicationErrorWithOptions(err.Error(), PreflightDaemonCheckFailedErrType,
		temporal.ApplicationErrorOptions{NonRetryable: true, Cause: err})
}

func (a *PreflightDaemonCheckActivity) Execute(ctx context.Context, input PreflightDaemonCheckInput) (PreflightDaemonCheckOutput, error) {
	// Resolve the user ID from the chat
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil {
		return PreflightDaemonCheckOutput{}, fmt.Errorf("failed to get chat for preflight check: %w", err)
	}

	// A run with no machine never wakes one. Its launch already refused a
	// workflow that hard-requires a machine, and the tools it is offered all
	// run without one, so there is nothing for this check to establish — and
	// waking here is exactly what must not happen.
	if chat.NoMachine {
		return PreflightDaemonCheckOutput{DaemonAvailable: false}, nil
	}

	// Resumed workflows can carry inputs from before launch-time pinning, or
	// a pin from before their chat moved to its workspace's machine.
	// Wake/check the same durable machine their tools will use.
	selector := runMachineSelector(ctx, a.rows, chat, input.DaemonSelector)

	project, err := a.rows.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return PreflightDaemonCheckOutput{}, fmt.Errorf("failed to get project for preflight check: %w", err)
	}
	if err := runMayUseMachine(ctx, a.chatProjects, a.rows, chat, project); err != nil {
		if machineCheckFailed(err) {
			return PreflightDaemonCheckOutput{}, err
		}
		// Not queued for the machine (terminal): no machine that connects
		// changes this, and every delivery would end here again.
		a.setBlocked(context.WithoutCancel(ctx), chat.ID, false)
		return PreflightDaemonCheckOutput{}, preflightVerdict(err)
	}

	// Use the RemoteExecutor's daemon router to check daemon availability.
	// We access it through the ToolExecutor interface.
	remoteExec, ok := a.toolExecutor.(*toolexec.RemoteExecutor)
	if !ok {
		// With a non-remote executor, daemon is always available.
		return PreflightDaemonCheckOutput{DaemonAvailable: true}, nil
	}

	router := remoteExec.DaemonRouter()
	if router == nil {
		return PreflightDaemonCheckOutput{}, preflightVerdict(errors.New("daemon router not configured"))
	}

	// What started the chat is its launch event's kind, read with the chat.
	ctx, triggered := withWakeSession(ctx, a.repo, a.triggers, chat, input.UserJWT)
	attended := !triggered

	online, err := router.IsDaemonOnline(ctx, chat.UserID, selector)
	if err != nil {
		// Infrastructure error — don't fail, let it proceed and fail at tool execution.
		return PreflightDaemonCheckOutput{DaemonAvailable: true}, nil
	}
	// Marker writes on exit paths must survive a cancelled ctx.
	exitCtx := context.WithoutCancel(ctx)

	if online {
		a.machineReady(exitCtx, input.ChatID)
		return PreflightDaemonCheckOutput{DaemonAvailable: true}, nil
	}

	// Offline. Preflight is the run's wake point: the only place, besides an
	// attended send, that may resume a suspended daemon. It wakes at most once
	// per execution, then waits for the daemon to attach.
	waker, ok := router.(toolexec.DaemonWaker)
	if !ok {
		return a.terminal(exitCtx, chat, selector, attended, input, errPreflightNoDaemon(nil))
	}
	// Read here, right before the wake, so a pause that lands while the check
	// looks around is still seen.
	if paused, err := a.paused(ctx); err != nil {
		return PreflightDaemonCheckOutput{}, err
	} else if paused {
		return a.whilePaused(exitCtx, input)
	}
	var daemonID string
	var wakeErr error
	if runWaker, isRunWaker := router.(toolexec.RunWaker); input.RunResume && isRunWaker {
		var res toolexec.WakeResult
		res, wakeErr = runWaker.WakeForRun(ctx, chat.UserID, selector)
		daemonID = res.DaemonID
	} else {
		daemonID, wakeErr = waker.EnsureAwake(ctx, chat.UserID, selector)
	}
	if wakeErr != nil && !toolexec.IsDaemonPending(wakeErr) {
		return a.terminal(exitCtx, chat, selector, attended, input, errPreflightNoDaemon(wakeErr))
	}
	// A machine that was removed, or whose failure to start has held, is not
	// on its way up however long the run waits: only its owner (Try again) or
	// the control plane can rebuild it. A Failed report that has not held yet
	// is waited out like any other machine coming up.
	failedSince, notComing := machineNotComing(ctx, router, chat.UserID, selector, timeOrZero(input.FailedSince), settleOrDefault(a.failedSettle))
	if notComing != nil {
		return a.terminal(exitCtx, chat, selector, attended, input, notComing)
	}

	// The daemon exists and is on its way up: this run waits rather than fails.
	a.setBlocked(ctx, input.ChatID, true)

	deadline := time.NewTimer(time.Duration(input.WaitSeconds) * time.Second)
	defer deadline.Stop()
	poll := a.pollInterval
	if poll <= 0 {
		poll = preflightPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		if input.WaitSeconds > 0 {
			select {
			case <-ctx.Done():
				// Cancelled or worker stopping: a continuing run re-sets the
				// marker in its next slice, a cancelled one must not keep it.
				a.setBlocked(exitCtx, input.ChatID, false)
				return PreflightDaemonCheckOutput{Waiting: true, FailedSince: timeOrNil(failedSince)}, nil
			case <-deadline.C:
				return a.sliceEnd(ctx, exitCtx, router, chat.UserID, chat, attended, selector, input, failedSince)
			case <-ticker.C:
			}
			if up, upErr := router.IsDaemonOnline(ctx, chat.UserID, selector); upErr == nil && up {
				a.setBlocked(exitCtx, input.ChatID, false)
				a.machineReady(exitCtx, input.ChatID)
				return PreflightDaemonCheckOutput{DaemonAvailable: true, DaemonID: daemonID}, nil
			}
			continue
		}
		return a.sliceEnd(ctx, exitCtx, router, chat.UserID, chat, attended, selector, input, failedSince)
	}
}

// sliceEnd closes a wait slice that ended with the daemon still down. A
// machine removed during the slice ends the wait, as does one whose Failed
// report (a run that began at failedSince) has now held; so does the final
// slice of the workflow's budget. Otherwise it reports Waiting, with the
// Failed run for the next slice to carry on, and the workflow decides when to
// look again.
func (a *PreflightDaemonCheckActivity) sliceEnd(ctx, exitCtx context.Context, router toolexec.DaemonRouter, userID string, chat *db.Chat, attended bool, selector *toolexec.DaemonSelector, input PreflightDaemonCheckInput, failedSince time.Time) (PreflightDaemonCheckOutput, error) {
	failedSince, notComing := machineNotComing(ctx, router, userID, selector, failedSince, settleOrDefault(a.failedSettle))
	if notComing != nil {
		return a.terminal(exitCtx, chat, selector, attended, input, notComing)
	}
	if !input.Final {
		if paused, err := a.paused(ctx); err == nil && paused {
			return a.whilePaused(exitCtx, input)
		}
		return PreflightDaemonCheckOutput{Waiting: true, FailedSince: timeOrNil(failedSince)}, nil
	}
	return a.terminal(exitCtx, chat, selector, attended, input,
		svcerr.WithClass(fmt.Errorf("Your machine didn't come online %s. Check that it is running (or start it from the machines page)", waitBudgetPhrase(input.WaitBudgetSeconds)), svcerr.ClassUser)) //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
}

// paused reports whether the run is paused: its row, as the boundary that
// refuses a paused run's work reads it (lifecycle.MayExecuteWork).
func (a *PreflightDaemonCheckActivity) paused(ctx context.Context) (bool, error) {
	if !activity.IsActivity(ctx) {
		return false, nil
	}
	return runPaused(ctx, a.runs, activity.GetInfo(ctx).WorkflowExecution.ID)
}

// runPaused reports whether the run workflowID reads paused. A run with no
// row yet, and a nil runs, is not.
func runPaused(ctx context.Context, runs WorkflowLoader, workflowID string) (bool, error) {
	if runs == nil || workflowID == "" {
		return false, nil
	}
	run, err := runs.LoadWorkflow(ctx, workflowID)
	if svcerr.IsNotFound(err) || (err == nil && run == nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read whether the run is paused: %w", err)
	}
	return run.Status == db.Paused(), nil
}

// whilePaused answers for a paused run whose machine is not connected: it is
// not woken, the chat does not say it waits for it, and nothing ends the run
// over it. The run keeps looking on its timer and is asked to look at once when
// it is resumed (PauseService.ResumeWorkflow); that look wakes the machine and
// judges it.
//
// Once the wait's budget is spent the run goes on without its machine, to the
// pause point right behind the startup checks. The first machine step after the
// resume wakes the machine (MachineResumeWake).
func (a *PreflightDaemonCheckActivity) whilePaused(ctx context.Context, input PreflightDaemonCheckInput) (PreflightDaemonCheckOutput, error) {
	a.setBlocked(ctx, input.ChatID, false)
	if !input.Final {
		return PreflightDaemonCheckOutput{Waiting: true}, nil
	}
	logging.InfoContext(ctx, "[PreflightDaemonCheck] The run was paused for its whole wait for a machine; it goes on to its pause without one",
		"chatID", input.ChatID)
	return PreflightDaemonCheckOutput{WithoutMachine: true}, nil
}

// terminal ends the run's wait for its machine with cause, the text the
// user is shown. The run that returns it fails, but an attended run's message
// is not dropped with it: the chat is marked as holding a message queued for
// its machine, and the api-server starts a run to deliver it once the machine
// connects (internal/queueddelivery). An unattended run's failure is its
// trigger's to report, as before.
//
// The queue records the machine this run waited for (selector), so delivery
// waits for THAT machine to connect. Without it delivery asked about the
// chat's pinned machine, or any of the user's: a run whose workflow targets
// another machine was delivered as soon as any machine was up, failed here
// again at once, and was re-queued and re-delivered on the next sweep —
// ~10k failed runs from one chat in 72h (prod, 2026-10-26).
//
// A paused run does not end here: its resume judges the machine (whilePaused).
func (a *PreflightDaemonCheckActivity) terminal(ctx context.Context, chat *db.Chat, selector *toolexec.DaemonSelector, attended bool, input PreflightDaemonCheckInput, cause error) (PreflightDaemonCheckOutput, error) {
	if paused, err := a.paused(ctx); err != nil {
		return PreflightDaemonCheckOutput{}, err
	} else if paused {
		return a.whilePaused(ctx, input)
	}
	a.setBlocked(ctx, chat.ID, false)
	if !attended {
		return PreflightDaemonCheckOutput{}, preflightVerdict(cause)
	}
	if _, err := a.repo.QueueChatForMachine(ctx, chat.ID, queuedMachine(selector)); err != nil {
		logging.ErrorContext(ctx, "[PreflightDaemonCheck] Failed to queue the message for the machine; the user will have to send it again",
			"chatID", chat.ID, "error", err)
		return PreflightDaemonCheckOutput{}, preflightVerdict(cause)
	}
	return PreflightDaemonCheckOutput{}, preflightVerdict(keepClass(cause, fmt.Errorf("%s. %s", strings.TrimRight(cause.Error(), ". "), queuedNote(chat))))
}

// keepClass gives the message terminal builds from cause cause's class when
// that is a user error, so it still crosses the activity boundary as one
// (benign) and the run's failure logs at INFO rather than becoming an issue:
// the user's machine being offline or gone is the system working. A machine
// that failed to start stays a server fault: that may well be ours.
func keepClass(cause, err error) error {
	if errclass.Classify(cause) == svcerr.ClassUser {
		return svcerr.WithClass(err, svcerr.ClassUser)
	}
	return err
}

// queuedMachine is the machine a queued message waits for, from the run's
// daemon selector; nil when the run named none (delivery then waits for the
// chat's pinned machine).
func queuedMachine(selector *toolexec.DaemonSelector) *db.QueuedMachine {
	if selector == nil || (selector.ID == "" && selector.Name == "" && selector.Type == "" && len(selector.Labels) == 0) {
		return nil
	}
	return &db.QueuedMachine{ID: selector.ID, Name: selector.Name, Type: selector.Type, Labels: selector.Labels}
}

// queuedForMachineNote is appended to every terminal wait failure of an
// attended run: the message stays queued (see terminal).
const queuedForMachineNote = "Your message is queued and will be sent as soon as your machine connects"

// queuedRunNote is queuedForMachineNote for a chat something other than a
// first send started (an agent, the API, the command line, Run now, the
// builder). What waits for the machine is the run, which may hold no message at
// all, and starting the workflow again would do its work twice.
const queuedRunNote = "This run starts again by itself as soon as your machine connects, so don't start it a second time"

// queuedNote is what a run of chat that ended waiting for its machine says will
// happen next. A chat from before launches were recorded has no kind: a first
// send started it.
func queuedNote(chat *db.Chat) string {
	switch core.TriggerEventKind(chat.LaunchKind) {
	case "", core.TriggerEventKindChatStart:
		return queuedForMachineNote
	default:
		return queuedRunNote
	}
}

// waitBudgetPhrase renders the workflow's wait budget for the terminal
// message: "within 10 minutes", "within 6 hours".
func waitBudgetPhrase(budgetSeconds int) string {
	switch budget := time.Duration(budgetSeconds) * time.Second; {
	case budget >= 2*time.Hour:
		return fmt.Sprintf("within %d hours", int(budget/time.Hour))
	case budget >= 2*time.Minute:
		return fmt.Sprintf("within %d minutes", int(budget/time.Minute))
	case budget >= time.Minute:
		return "within a minute"
	default:
		return "in time"
	}
}

// machineStateReader is the registry read that tells a machine still coming
// up from one that is not coming: failed to start, or removed. Declared here,
// at the consumer; *toolexec.NATSDaemonRouter implements it. A router that
// does not is read as always coming up.
type machineStateReader interface {
	MachineState(ctx context.Context, userID string, selector *toolexec.DaemonSelector) (toolexec.MachineState, error)
}

// machineNotComing returns the user-facing reason the machine this run waits
// for will not attach on its own, or nil while it may still come up.
//
// A removed machine is not coming at once. A Failed report is believed only
// once it has held for settle (machinefailure): the control plane reports
// Failed for moments it recovers from by itself, a resumed machine's pod
// handover or a VM's death, and the machine comes back seconds later. So it
// also returns the start of the machine's unbroken run of Failed reports,
// carried on from failedSince (zero when it is not reporting Failed), for the
// caller to pass to its next look. A failed registry read is not a look: the
// wait goes on, the run unchanged, and asks again.
func machineNotComing(ctx context.Context, router toolexec.DaemonRouter, userID string, selector *toolexec.DaemonSelector, failedSince time.Time, settle time.Duration) (time.Time, error) {
	reader, ok := router.(machineStateReader)
	if !ok {
		return time.Time{}, nil
	}
	state, err := reader.MachineState(ctx, userID, selector)
	if err != nil {
		logging.WarnContext(ctx, "[PreflightDaemonCheck] Could not read the machine's state; still waiting for it",
			"userID", userID, "error", err)
		return failedSince, nil
	}
	if !state.Exists {
		return time.Time{}, svcerr.WithClass(errors.New("This chat's machine was removed"), svcerr.ClassUser) //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
	}
	now := time.Now()
	failedSince = machinefailure.RunStart(failedSince, state.Failed, now)
	if !state.Failed {
		return failedSince, nil
	}
	if !machinefailure.Believed(failedSince, now, settle) {
		logging.InfoContext(ctx, "[PreflightDaemonCheck] The machine reports it failed to start; waiting to see whether the control plane recovers it",
			"userID", userID, "daemonID", state.DaemonID, "failedFor", now.Sub(failedSince).Round(time.Second), "reason", state.StatusMessage)
		return failedSince, nil
	}
	if reason := strings.TrimSpace(state.StatusMessage); reason != "" {
		return failedSince, fmt.Errorf("Your machine failed to start: %s", strings.TrimRight(reason, ". ")) //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
	}
	return failedSince, errors.New("Your machine failed to start") //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
}

// settleOrDefault is an activity's Failed settle window: machinefailure.Settle
// unless a test set its own.
func settleOrDefault(settle time.Duration) time.Duration {
	if settle <= 0 {
		return machinefailure.Settle
	}
	return settle
}

// timeOrZero and timeOrNil convert between an activity's optional wire time
// and the zero-means-none time the wait loop keeps.
func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// machineReady clears a queued-for-machine marker an earlier run left: this
// run has its machine and is about to read the message, so nothing is queued
// any more. Whichever path started the run (the delivery the machine's
// connect triggered, or the user's own send) normally cleared it already; this
// is the backstop that keeps a stale marker from outliving the run that
// answered it. A cheap UPDATE that matches no row when there is none.
func (a *PreflightDaemonCheckActivity) machineReady(ctx context.Context, chatID string) {
	if _, err := a.repo.SetChatQueuedForMachine(ctx, chatID, false); err != nil {
		logging.WarnContext(ctx, "[PreflightDaemonCheck] Failed to clear the queued-for-machine marker", "chatID", chatID, "error", err)
	}
}

// setBlocked records whether the run is parked waiting for its machine, which
// the chat list surfaces as WAITING_FOR_DAEMON. Best-effort.
func (a *PreflightDaemonCheckActivity) setBlocked(ctx context.Context, chatID string, blocked bool) {
	if err := a.repo.SetChatDaemonBlocked(ctx, chatID, blocked); err != nil {
		logging.WarnContext(ctx, "[PreflightDaemonCheck] Failed to update daemon-blocked marker", "chatID", chatID, "blocked", blocked, "error", err)
	}
}

// errPreflightNoDaemon is the run's failure when no machine it may use is
// connected or coming up, with the wake's error as its cause (nil: no waker).
// It is a user error — the user starts a machine, nobody else has to act —
// unless the wake failed for a reason of ours (the control plane refusing,
// a registry read failing), which stays a server fault and an issue.
func errPreflightNoDaemon(cause error) error {
	msg := "this workflow requires a daemon but none is available. Start one locally with 'reliant daemon start' or deploy a cloud daemon"
	if cause == nil {
		return svcerr.WithClass(errors.New(msg), svcerr.ClassUser)
	}
	if errors.Is(cause, toolexec.ErrNoSessionToWake) {
		// The machine is there, and the error says what to do about it.
		return cause
	}
	return keepClass(cause, errors.New(msg+": "+cause.Error()))
}
