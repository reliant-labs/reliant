// Copyright (c) 2025 Reliant Labs. All rights reserved.
//
// Temporal workflow/activity code. The exported functions are registered with
// the Temporal SDK by name and invoked by the runtime, not through a Go
// interface a caller could substitute. Determinism constraints, not an
// interface, define this boundary.
//
//forge:exclude-contract: reconciles DB workflow state against Temporal; a background reconciler, Temporal-SDK shaped
package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/observe"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/telemetry"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/terminaltx"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// Reconciler detects and repairs mismatches between Temporal workflow state
// and database state. Temporal is the source of truth for execution state.
// The DB workflows.status is a cache that can become stale when:
// - Temporal workflow crashes before completion activity runs
// - Server restarts during workflow execution
// - Temporal workflow expires (retention period)
// - Activity failures prevent status updates
//
// When drift is detected, the Reconciler updates the DB to match Temporal
// using UpdateWorkflowStatus, which triggers activity event emission to
// update the frontend in real-time.
//
// The Reconciler also handles truly stuck tasks (activities/workflow tasks
// lost from Temporal's queue). A stuck task is only acted on after it has
// been observed stuck across multiple consecutive reconcile passes while the
// task queue had active pollers (a worker that is down or rebuilding is NOT
// a stuck task — Temporal re-dispatches everything when the worker returns).
// Once confirmed, recovery is attempted via workflow reset (replay from just
// before the lost task); termination + mark-failed is the fallback only if
// the reset fails.
//
// Finally, a cause-agnostic PROGRESS WATCHDOG covers the failure classes the
// enumerated detectors (stuck-in-Scheduled, wedged-task) cannot: a RUNNING
// workflow that the user is waiting on, with ZERO pending work in Temporal
// (no pending workflow task, activities, children, or nexus ops) and a
// HistoryLength that stops growing, is a workflow that claims to be healthy
// while doing nothing. Legitimate user-input waits are excluded (see
// observeProgress for the discriminator). Detection only alerts; a further
// confirmation window must elapse before the workflow is terminated, marked
// failed (checkpoint preserved), and the user is told how to resume.
//
// INTERVENTIONS ARE OPT-IN AND OFF BY DEFAULT for two of the destructive
// paths above — stuck-task reset/terminate and progress-stall terminate —
// which only run when ReconcilerConfig.Interventions is true. They were
// written when the workflow system was unstable; today they fire on a
// sluggish host rather than on a bug, and on 2026-09-29 the wedge detector
// (then reading only the attempt counter) terminated a healthy chat and its
// six in-flight sub-agents because its workflow tasks were merely TIMING OUT
// on an overloaded laptop. See dev-docs/incidents/2026-09-29-reconciler-false-wedge.md.
// Detection still runs and still logs; with interventions disabled each path
// logs one WARN per streak and takes no action.
//
// The wedge path is unconditional again: it now acts only when the run's
// history records a workflow-task FAILURE that every retry repeats (a replay
// divergence, or a panic in workflow code), never on a timeout. Leaving that
// alone is what kept chats 97654413 and 3f03dc31 "active" with nothing running
// for hours after the 2026-10-09 deploy. Everything else — lost-workflow
// repair, status drift / silent-termination repair, orphan reaps,
// stranded-spawn repairs, orphaned mailbox resolution — is unconditional too.
//
// Every anomaly class increments reliant_reconciler_anomalies_total and logs
// at ERROR (each an issue in forge's ClickStack).
type Reconciler struct {
	repo       ReconcilerStore
	messages   handlers.TransitionMessageWriter
	runEvents  runevents.Store
	chats      Chats
	pending    PendingApprovals
	toolCalls  ToolCallLists
	workflows  WorkflowLoader
	daemons    DaemonReader
	approvals  Approvals
	questions  Questions
	mailbox    Mailbox
	orphans    Orphans
	tempClient client.Client

	// runLocks is the run-control lock resolveOrphanedAgentMessages marks
	// mail under (SetRunControlLocks).
	runLocks runs.RunControlLocks

	// owners answers whose chat a pass is working on, so the records it logs
	// name a user (see scope).
	owners *telemetry.ChatOwnerCache

	// Background polling state
	mu          sync.Mutex
	stopPolling chan struct{}
	pollDone    chan struct{}
	isRunning   bool

	// Configuration
	pollInterval            time.Duration
	stuckActivityThreshold  time.Duration
	taskQueue               string
	namespace               string
	stuckConfirmationPasses int
	stuckConfirmationWindow time.Duration
	wedgeAttemptThreshold   int
	progressStallPasses     int
	progressStallWindow     time.Duration

	// interventions gates the three destructive paths (see the type doc and
	// ReconcilerConfig.Interventions). False = detect and log only.
	interventions bool

	// bgDaemons reaches the daemons that run backgrounded tool calls, for
	// reconcileBackgroundedProcesses. Unset disables that sweep. Atomic
	// because the server builds the daemon router after the poll loop has
	// started, so the set and the loop's read are on different goroutines.
	bgDaemons atomic.Pointer[backgroundProcessDaemonsHolder]

	// heldRunActivity is where reassertHeldRunWork says a held run's
	// background work keeps its machine awake. Unset disables it. Atomic for
	// the same reason as bgDaemons.
	heldRunActivity atomic.Pointer[heldRunActivityHolder]

	// queued starts the runs that deliver undelivered messages: a wedged
	// run's, and those queued for a machine that is back. Unset disables
	// both. Atomic for the same reason as bgDaemons.
	queued atomic.Pointer[queuedDeliveryHolder]
	// owedAnswers sends recorded answers still owed (SetOwedAnswers).
	owedAnswers atomic.Pointer[owedAnswersHolder]
	// owedDecisions sends saved decisions still owed (SetOwedDecisions).
	owedDecisions atomic.Pointer[owedDecisionsHolder]

	// continueMu guards autoContinues: per chat, when the reconciler started
	// a run to carry on after ending one (continueAfterEnd). In memory for
	// the same reason as stuckObservations; it only bounds a loop.
	continueMu    sync.Mutex
	autoContinues map[string][]time.Time

	// stuckMu guards stuckObservations, the in-memory debounce state for
	// stuck-task handling. In-memory tracking is acceptable here: a single
	// reconciler process runs per deployment, and even if multiple replicas
	// ran, each replica debouncing independently only makes destructive
	// actions rarer (each must confirm on its own), while the
	// CompareAndSwapWorkflowStatus CAS already guards against duplicate
	// terminal transitions. A process restart merely restarts the debounce.
	stuckMu           sync.Mutex
	stuckObservations map[string]*stuckObservation

	// progressMu guards progressObservations, the in-memory streak tracking
	// for the cause-agnostic progress watchdog. Same in-memory rationale as
	// stuckObservations: a restart merely restarts the streak, and the CAS
	// transition guards duplicate terminal actions.
	progressMu           sync.Mutex
	progressObservations map[string]*progressObservation

	// resetGuard bounds reset-and-replay attempts per workflow so a
	// deterministically-failing run is not reset forever. Optional (nil = always
	// allow); shared with the PauseService resume path via SetResetGuard so both
	// resetters count against a single per-workflow bound.
	resetGuard *v2workflow.ResetAttemptGuard

	// approvalFeedRepaired is set once announceApprovalResolutions has run to
	// completion in this process (see it).
	approvalFeedRepaired atomic.Bool

	// The stall watchdog (stall_watchdog.go): its mode, idle ceiling, the
	// run lifecycle it stops a stalled execution through, where it records
	// what it found, the converter that decodes a run's start input (for the
	// run id it records under), and its in-memory streaks (same rationale as
	// progressObservations). clock is time.Now outside tests.
	stallMode         StallWatchdogMode
	stallMaxIdle      time.Duration
	runs              RunTerminator
	observations      StallRecorder
	usageLimits       UsageLimitWaits
	dataConverter     converter.DataConverter
	prLinks           PRLinker
	clock             func() time.Time
	stallMu           sync.Mutex
	stallObservations map[string]*stallObservation
}

// SetApprovals gives the approval sweep the store it reads and closes through;
// without it the sweep does nothing.
func (r *Reconciler) SetApprovals(a Approvals) { r.approvals = a }

// SetRunControlLocks gives the orphaned-mailbox sweep the lock it shares with
// everything that starts a run for a chat; without it the sweep does nothing.
func (r *Reconciler) SetRunControlLocks(l runs.RunControlLocks) { r.runLocks = l }

// SetResetGuard installs the shared reset-attempt guard (see
// v2workflow.ResetAttemptGuard). Nil-safe: an unset guard always allows resets.
func (r *Reconciler) SetResetGuard(g *v2workflow.ResetAttemptGuard) {
	r.resetGuard = g
}

// stuckObservation tracks one workflow's stuck task across reconcile passes.
type stuckObservation struct {
	taskType      string    // "workflow" or "activity"
	activityID    string    // only set for taskType == "activity"
	firstObserved time.Time // when this stuck task was first seen (pollers active)
	passes        int       // consecutive poller-active passes observing this same stuck task

	// disabledLogged records that the "intervention disabled, would have
	// acted" WARN already fired for this streak, so a confirmed condition
	// logs once rather than on every 30s pass until it clears.
	disabledLogged bool

	// wedgeAttempt and wedgeFailedEventID are the baseline a wedge streak is
	// measured against (wedge observations only): the pending workflow task's
	// attempt count, and the id of the WorkflowTaskFailed event the history
	// records, as first observed. See observeWedge.
	wedgeAttempt       int32
	wedgeFailedEventID int64
}

// progressObservation tracks one RUNNING workflow's static-history streak for
// the cause-agnostic progress watchdog. A streak only accumulates while the
// workflow is in the suspicious "quiescent" shape (running, zero pending
// work); any pass with pending work, or any HistoryLength change, resets it.
type progressObservation struct {
	historyLength int64     // HistoryLength the streak is anchored to
	firstObserved time.Time // when this static-history streak started
	passes        int       // consecutive quiescent passes at this historyLength
	detected      bool      // detection-stage anomaly already reported once

	// disabledLogged: same once-per-streak guard as stuckObservation.
	disabledLogged bool
}

// Anomaly classes for metrics/alerting. These are the label values of
// reliant_reconciler_anomalies_total; keep them in sync with the metric's
// help text in internal/observability/metrics.go.
const (
	anomalyStuckReset                      = "stuck_reset"
	anomalyWedgeTerminated                 = "wedge_terminated"
	anomalyLostWorkflowRepaired            = "lost_workflow_repaired"
	anomalyProgressStallDetected           = "progress_stall_detected"
	anomalyProgressStallConfirmed          = "progress_stall_confirmed"
	anomalyResetFailedTerminated           = "reset_failed_terminated"
	anomalyResetAttemptsExhausted          = "reset_attempts_exhausted"
	anomalyOrphanDescendantReaped          = "orphan_descendant_reaped"
	anomalyOrphanThreadReaped              = "orphan_thread_reaped"
	anomalyStrandedSpawnRepaired           = "stranded_spawn_repaired"
	anomalyStrandedBackgroundSpawnRepaired = "stranded_background_spawn_repaired"
	// anomalyOrphanThreadReapedAfterTerminate is anomalyOrphanThreadReaped
	// for a run Temporal ended by hard stop (terminate, execution timeout),
	// where no workflow code ran to cascade. Expected, not a bug; see
	// reapOrphanedThreads.
	anomalyOrphanThreadReapedAfterTerminate = "orphan_thread_reaped_after_terminate"
	// anomalyStrandedBackgroundSpawnUndeliverable is the same repair, but
	// for a spawn whose parent thread was ALREADY terminal when the repair
	// ran — the common case, because the parent dying is usually what
	// stranded the child. The report is recorded undelivered rather than
	// queued; see repairStrandedBackgroundSpawns. Split from the class
	// above because the two say different things operationally: one is "the
	// parent will read this at its next step", the other is "nobody will
	// ever read this, and the run lost a sub-agent's result."
	anomalyStrandedBackgroundSpawnUndeliverable = "stranded_background_spawn_undeliverable"
	anomalyOrphanedAgentMessagesResolved        = "orphaned_agent_messages_resolved"
	// anomalyBackgroundedProcessClosed counts backgrounded tool calls moved off
	// status 6 because their process ended. Not a fault — it is the normal
	// lifecycle of every backgrounded call — but counted so a spike (a daemon
	// restart closing many at once) is visible.
	anomalyBackgroundedProcessClosed = "backgrounded_process_closed"
	// anomalySilentTerminalDrift is a run that ended terminally in Temporal
	// without ever reporting it — the DB still said running/paused when this
	// pass found it — although its own code ran to that end: a missed report,
	// a bug. See logSilentEnd and emitSilentTerminationError.
	anomalySilentTerminalDrift = "silent_terminal_drift"
	// anomalySilentTerminalDriftExpected is the same repair where nothing
	// could have reported the end: Temporal stopped the run outright (a hard
	// TERMINATE — operator, history cap — or a timeout), so no completion
	// handler ran; or the failure that ended it is the user's to act on.
	// Expected; logged at INFO.
	anomalySilentTerminalDriftExpected = "silent_terminal_drift_expected"
	// anomalyOrphanDescendantReapedAfterTerminate is anomalyOrphanDescendantReaped
	// for a run Temporal stopped outright, where no workflow code ran to
	// cascade. Expected, not a bug; see reapOrphanedDescendants.
	anomalyOrphanDescendantReapedAfterTerminate = "orphan_descendant_reaped_after_terminate"
	// anomalyStrandedStartFailed is a PENDING root whose launch committed but
	// whose run never reached Temporal within strandedStartBound, with no
	// failed start recorded: whoever was starting it died between the commit
	// and the start, or lost the write. Recorded as a failed start, so a
	// trigger's next fire stops treating it as in flight. See
	// markStrandedStarts.
	anomalyStrandedStartFailed = "stranded_start_failed"
	// anomalyStrandedStartRepaired is the same PENDING root, but Temporal has
	// its run: the launch's mark-active was lost. Moved to ACTIVE.
	anomalyStrandedStartRepaired = "stranded_start_repaired"
	// anomalyStaleApprovalClosed is a pending approval whose wait was already
	// over (its run finished or was cancelled, its chat archived or gone),
	// closed as CANCELLED. See resolveStaleApprovals.
	anomalyStaleApprovalClosed = "stale_approval_closed"
	// anomalyApprovalResolutionAnnounced is a closed approval whose chat feed
	// still said pending, announced now. See announceApprovalResolutions.
	anomalyApprovalResolutionAnnounced = "approval_resolution_announced"
)

// Debounce defaults: a stuck task must be observed on at least
// DefaultStuckConfirmationPasses consecutive poller-active reconcile passes,
// spanning at least DefaultStuckConfirmationWindow, before any recovery
// action is taken. Both must hold. This absorbs transient scheduling delays
// and worker restarts that DescribeTaskQueue's poller history hasn't aged
// out yet.
const (
	DefaultStuckConfirmationPasses = 3
	DefaultStuckConfirmationWindow = 3 * time.Minute
)

// DefaultWedgeAttemptThreshold is the pending WORKFLOW task attempt count at
// which the reconciler reads a running workflow's history to learn why the
// task keeps coming back: 2, the first retry, because attempt 2 exists only
// once a task has failed or timed out. It is a wedge only if the history
// records a failure every retry repeats (the classic cause is a
// non-deterministic replay error — TMPRL1100 — after worker code changed
// mid-run), and a worker polling now has failed it again (observeWedge); a
// task that keeps timing out is slow, not wedged.
//
// It was 5, behind a 3-pass, 3-minute debounce. Temporal retried chat
// 66a045ce's diverged task about once a minute (attempts 1–4 from 14:42 to
// 14:44 UTC, 2026-10-10), so the reconciler had not looked at it at all when
// an operator terminated it by hand after three minutes. The evidence — a
// recorded deterministic failure, repeated by a live worker — is what makes a
// wedge; the attempt count only decides when to go and read it.
const DefaultWedgeAttemptThreshold = 2

// The task types pollersActive gates on: workflow and activity pollers.
const (
	pollerTaskWorkflow = "workflow"
	pollerTaskActivity = "activity"
)

// wedgeObservationTaskType is the debounce identity used for wedged workflow
// tasks, distinct from the "workflow"/"activity" stuck-in-Scheduled classes.
const wedgeObservationTaskType = "wedged-workflow-task"

// Progress-watchdog defaults. This is a tripwire for UNKNOWN failure causes,
// not a hair trigger: a workflow must sit in the quiescent shape (running,
// zero pending work, HistoryLength frozen) for at least
// DefaultProgressStallPasses consecutive passes spanning at least
// DefaultProgressStallWindow before it is even REPORTED (detection stage:
// ERROR log + metric, no action). The destructive response (terminate + mark
// failed + resumable chat message) requires double both thresholds
// (progressStallConfirmMultiplier) — with the default 30s poll interval,
// detection at ~10 minutes and action at ~20 minutes of provable inactivity.
//
// Legitimate long waits do not reach either stage — see observeProgress for
// the pause / ask-question / approval discriminator.
const (
	DefaultProgressStallPasses = 4
	DefaultProgressStallWindow = 10 * time.Minute

	// progressStallConfirmMultiplier scales the detection thresholds (both
	// passes and wall-clock window) up to the confirmation thresholds.
	progressStallConfirmMultiplier = 2
)

// progressStallChatMessage is posted to the chat when a confirmed progress
// stall is terminated. It is accurate because the run is marked failed with
// its position checkpoint preserved, and SendMessage starts the next run in
// resume-at-position mode.
const progressStallChatMessage = "This conversation's workflow stopped making progress and was stopped as a precaution. It will resume where it left off when you send a message."

// wedgeInterruptedChatMessage is posted to the chat when a wedged run is
// terminated. It is accurate because the terminated run is marked failed in
// the DB and SendMessage starts the next run in resume-at-position mode.
const wedgeInterruptedChatMessage = "This conversation's workflow was interrupted by an update and will resume where it left off when you send a message."

// silentTerminationErrorType is the ErrorUpdate.activity_type carried by the
// error the reconciler emits for a run that died without reporting it. It
// names the CAUSE rather than an activity, because no activity was involved:
// the run was killed from outside and the UI's per-activity naming has
// nothing to work with.
const silentTerminationErrorType = "workflow_terminated"

// The copy a user reads when their run ended without reporting it. It says
// what happened in their terms and what happens next; Temporal's own close
// reason is operator-facing text ("orchestrator: wedged on TMPRL1100 ...")
// and goes to the log, never to the chat. Each variant is accurate because
// the run is marked failed with its position checkpoint deliberately
// preserved (see the "failed" case in activities/handlers/workflow_status.go),
// which routes the next SendMessage into resume-at-position.
const (
	// silentTerminationContinuedSummary: the reconciler has already started
	// the run that answers the user's message (continueAfterEnd).
	silentTerminationContinuedSummary = "This run was interrupted and restarted from your last message — nothing you sent was lost."
	// silentTerminationSummary: nothing was owed, so the user continues it.
	silentTerminationSummary = "This run was stopped before it finished. Send a message to continue from where it left off."

	silentTimeoutContinuedSummary = "This run ran past its time limit and was restarted from your last message — nothing you sent was lost."
	silentTimeoutSummary          = "This run ran past its time limit and was stopped. Send a message to continue from where it left off."

	// The same in a held chat, where a message would be refused now, with the
	// reason.
	silentTerminationHeldSummary = "This run was stopped before it finished. This chat is on hold; once that has ended, its owner can continue it from where it left off."
	silentTimeoutHeldSummary     = "This run ran past its time limit and was stopped. This chat is on hold; once that has ended, its owner can continue it from where it left off."
)

// ReconcilerConfig contains configuration for the Reconciler
type ReconcilerConfig struct {
	// PollInterval is how often the background reconciliation runs
	// Default: 30 seconds
	PollInterval time.Duration

	// StuckActivityThreshold is how long a task can be in "Scheduled" state
	// without being picked up before it's considered a stuck-task
	// observation (recovery only happens after the debounce confirms it).
	// Default: 30 seconds
	StuckActivityThreshold time.Duration

	// TaskQueue is the Temporal task queue whose pollers gate stuck-task
	// handling. Default: the shared workflow task queue.
	TaskQueue string

	// Namespace is the Temporal namespace used for reset requests.
	// Default: the reliant namespace.
	Namespace string

	// StuckConfirmationPasses is how many consecutive poller-active
	// reconcile passes must observe the same stuck task before recovery.
	// Default: DefaultStuckConfirmationPasses.
	StuckConfirmationPasses int

	// StuckConfirmationWindow is the minimum wall-clock time a stuck task
	// must persist (with pollers active) before recovery.
	// Default: DefaultStuckConfirmationWindow.
	StuckConfirmationWindow time.Duration

	// WedgeAttemptThreshold is the pending workflow task attempt count at
	// which the reconciler reads the run's history to see whether it is
	// wedged (workflow task failing forever, e.g. non-deterministic replay
	// after a code update). Default: DefaultWedgeAttemptThreshold.
	WedgeAttemptThreshold int

	// ProgressStallPasses is how many consecutive quiescent passes (running,
	// zero pending work, HistoryLength frozen) must observe a workflow before
	// a progress stall is REPORTED. Action requires double this.
	// Default: DefaultProgressStallPasses.
	ProgressStallPasses int

	// ProgressStallWindow is the minimum wall-clock time a static-history
	// streak must span before a progress stall is REPORTED. Action requires
	// double this. Default: DefaultProgressStallWindow.
	ProgressStallWindow time.Duration

	// Interventions enables two of the reconciler's DESTRUCTIVE recovery
	// paths: resetting (or terminating) a confirmed stuck task, and
	// terminating a confirmed progress stall. Each of those also writes a
	// terminal DB status and a chat message. (Ending a wedged run is not
	// gated: see the paragraph on re-enabling below.)
	//
	// DEFAULT FALSE, deliberately. These detectors date from when the
	// workflow system was unstable; the system is stable now, and their
	// failure mode is to kill a healthy run. On 2026-09-29 the wedge
	// detector terminated a healthy chat — and with it six in-flight
	// sub-agents running inline in the same Temporal execution — because an
	// overloaded laptop made its workflow tasks TIME OUT. The run had zero
	// WORKFLOW_TASK_FAILED events; it was slow, not stuck. Full write-up:
	// dev-docs/incidents/2026-09-29-reconciler-false-wedge.md.
	//
	// The code is kept rather than deleted so it can be brought back. The
	// wedge detector met the bar set for re-enabling it — it reads the run's
	// history and acts only on a recorded WORKFLOW_TASK_FAILED that every
	// retry repeats, never on WORKFLOW_TASK_TIMED_OUT — so it no longer
	// consults this switch.
	//
	// Disabling changes only those three paths. Detection still runs and
	// still logs (one WARN per workflow per streak saying what it would have
	// done), and every non-destructive sweep — lost-workflow repair, status
	// drift and silent-termination repair, orphan descendant/thread reaps,
	// stranded-spawn repairs, orphaned mailbox resolution — is unaffected.
	Interventions bool

	// StallWatchdog is the stall watchdog's mode (stall_watchdog.go),
	// reconciler.stall_watchdog in the server config. Zero is off.
	StallWatchdog StallWatchdogMode

	// StallMaxIdle is the stall watchdog's idle ceiling: how long a run may
	// go without progress, with nothing in flight, before it is stalled.
	// Default: DefaultStallMaxIdle.
	StallMaxIdle time.Duration
}

// DefaultConfig returns the default reconciler configuration
func DefaultConfig() *ReconcilerConfig {
	return &ReconcilerConfig{
		PollInterval:            30 * time.Second,
		StuckActivityThreshold:  30 * time.Second,
		TaskQueue:               v2workflow.SharedTaskQueue,
		Namespace:               v2workflow.TemporalNamespace,
		StuckConfirmationPasses: DefaultStuckConfirmationPasses,
		StuckConfirmationWindow: DefaultStuckConfirmationWindow,
		WedgeAttemptThreshold:   DefaultWedgeAttemptThreshold,
		ProgressStallPasses:     DefaultProgressStallPasses,
		ProgressStallWindow:     DefaultProgressStallWindow,
		// Interventions is intentionally left false — see the field doc.
	}
}

// New creates a new workflow reconciler. Zero-valued config fields fall back
// to DefaultConfig values. Plain Deps, not a forge contract package: it is
// built by hand by the api server's NewWorkflowReconciler provider.
func New(deps Deps) *Reconciler {
	repo, tempClient, config := deps.Store, deps.Temporal, deps.Config
	messages := deps.Messages
	if messages == nil {
		// Preserve callers that supplied message persistence through Store.
		messages, _ = repo.(handlers.TransitionMessageWriter)
		if messages == nil {
			messages = unavailableMessageWriter{}
		}
	}
	chats := deps.Chats
	def := DefaultConfig()
	if config == nil {
		config = def
	}
	cfg := *config
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = def.PollInterval
	}
	if cfg.StuckActivityThreshold <= 0 {
		cfg.StuckActivityThreshold = def.StuckActivityThreshold
	}
	if cfg.TaskQueue == "" {
		cfg.TaskQueue = def.TaskQueue
	}
	if cfg.Namespace == "" {
		cfg.Namespace = def.Namespace
	}
	if cfg.StuckConfirmationPasses <= 0 {
		cfg.StuckConfirmationPasses = def.StuckConfirmationPasses
	}
	if cfg.StuckConfirmationWindow <= 0 {
		cfg.StuckConfirmationWindow = def.StuckConfirmationWindow
	}
	if cfg.WedgeAttemptThreshold <= 0 {
		cfg.WedgeAttemptThreshold = def.WedgeAttemptThreshold
	}
	if cfg.ProgressStallPasses <= 0 {
		cfg.ProgressStallPasses = def.ProgressStallPasses
	}
	if cfg.ProgressStallWindow <= 0 {
		cfg.ProgressStallWindow = def.ProgressStallWindow
	}
	stallMode := cfg.StallWatchdog
	if stallMode == "" {
		stallMode = StallWatchdogOff
	}
	if _, err := ParseStallWatchdogMode(string(stallMode)); err != nil {
		logging.Error("[Reconciler] Unknown stall watchdog mode; the watchdog stays off", "mode", string(stallMode))
		stallMode = StallWatchdogOff
	}
	if stallMode == StallWatchdogEnforce && deps.Runs == nil {
		logging.Error("[Reconciler] Stall watchdog set to enforce with no run terminator; it reports instead")
		stallMode = StallWatchdogReport
	}
	if stallMode != StallWatchdogOff {
		logging.Info("[Reconciler] Stall watchdog is ON", "mode", string(stallMode))
	}
	stallMaxIdle := cfg.StallMaxIdle
	if stallMaxIdle <= 0 {
		stallMaxIdle = DefaultStallMaxIdle
	}
	dataConverter := deps.DataConverter
	if dataConverter == nil {
		dataConverter = rtemporal.NewFlexibleDataConverter()
	}
	return &Reconciler{
		stallMode:               stallMode,
		stallMaxIdle:            stallMaxIdle,
		runs:                    deps.Runs,
		observations:            deps.Observations,
		usageLimits:             deps.UsageLimits,
		dataConverter:           dataConverter,
		prLinks:                 deps.PRLinks,
		clock:                   time.Now,
		stallObservations:       make(map[string]*stallObservation),
		repo:                    repo,
		messages:                messages,
		runEvents:               deps.RunEvents,
		chats:                   chats,
		pending:                 deps.PendingApprovals,
		toolCalls:               deps.ToolCalls,
		questions:               deps.Questions,
		mailbox:                 deps.Mailbox,
		orphans:                 deps.Orphans,
		workflows:               deps.Workflows,
		daemons:                 deps.Daemons,
		tempClient:              tempClient,
		owners:                  telemetry.NewChatOwnerCache(chatOwnerOf(chats), time.Hour, 10000),
		pollInterval:            cfg.PollInterval,
		stuckActivityThreshold:  cfg.StuckActivityThreshold,
		taskQueue:               cfg.TaskQueue,
		namespace:               cfg.Namespace,
		stuckConfirmationPasses: cfg.StuckConfirmationPasses,
		stuckConfirmationWindow: cfg.StuckConfirmationWindow,
		wedgeAttemptThreshold:   cfg.WedgeAttemptThreshold,
		progressStallPasses:     cfg.ProgressStallPasses,
		progressStallWindow:     cfg.ProgressStallWindow,
		interventions:           cfg.Interventions,
		stuckObservations:       make(map[string]*stuckObservation),
		progressObservations:    make(map[string]*progressObservation),
		autoContinues:           make(map[string][]time.Time),
		stopPolling:             make(chan struct{}),
		pollDone:                make(chan struct{}),
	}
}

// unavailableMessageWriter keeps recovery notes best-effort when neither a
// writer nor a legacy message-capable store was supplied.
type unavailableMessageWriter struct{}

func (unavailableMessageWriter) SaveMessageToThread(context.Context, string, string, int32, string, *string, []string, *int32) (*db.Message, error) {
	return nil, errors.New("reconciler message writer is not configured")
}

// chatOwnerOf reads a chat's user off chats.
func chatOwnerOf(repo Chats) func(ctx context.Context, chatID string) (string, error) {
	return func(ctx context.Context, chatID string) (string, error) {
		chat, err := repo.GetChat(ctx, chatID)
		if err != nil || chat == nil {
			return "", err
		}
		return chat.UserID, nil
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// scope returns ctx scoped to the run a pass is working on, so every record
// logged with it (logging.*Context) carries user.id, reliant.chat.id, thread.id
// and workflow.id without each of the sweep's log calls saying so. A reconciler
// has no request to take a user from; the chat's owner is the user an issue
// raised here affected.
func (r *Reconciler) scope(ctx context.Context, chatID, threadID, workflowID string) context.Context {
	return telemetry.WithRunScope(ctx, telemetry.RunScope{
		UserID:     r.owners.Owner(ctx, chatID),
		ChatID:     chatID,
		ThreadID:   threadID,
		WorkflowID: workflowID,
	})
}

// TemporalWorkflowState represents the actual state from Temporal
type TemporalWorkflowState struct {
	Exists    bool              // Whether the workflow exists in Temporal
	Status    db.WorkflowStatus // Mapped status (only valid if Exists is true)
	RunID     string            // Current run ID (only valid if Exists is true)
	IsRunning bool              // True if Temporal says workflow is running

	// Stuck task detection (can be activity OR workflow task)
	HasStuckTask       bool          // True if a task is stuck in Scheduled state
	StuckTaskType      string        // "activity" or "workflow"
	StuckActivityID    string        // Activity ID (only if StuckTaskType == "activity")
	StuckActivityType  string        // Activity type name (only if StuckTaskType == "activity")
	StuckTaskScheduled time.Time     // When the stuck task was scheduled
	StuckDuration      time.Duration // How long it's been stuck

	// Wedged workflow task detection: the pending WORKFLOW task is being
	// picked up and failing over and over (attempt count keeps climbing),
	// so it never sits in Scheduled long enough to look "stuck". The classic
	// cause is a non-deterministic replay error after worker code changed
	// mid-run. Reset is USELESS for this class — replay re-diverges — so
	// recovery is terminate + mark failed + resume-at-position on the next
	// user message.
	HasWedgedWorkflowTask bool  // attempt >= threshold AND the history records a deterministic failure
	WedgedTaskAttempt     int32 // Attempt count of the pending workflow task (set whenever >= threshold)
	// WedgeOutcome is how the run's latest workflow task ended, read from its
	// history whenever the attempt count crossed the threshold.
	WedgeOutcome v2workflow.WorkflowTaskOutcome

	// Progress-watchdog inputs (only populated while IsRunning). Together
	// they define the suspicious "quiescent" shape: a running workflow with
	// zero pending work whose HistoryLength has stopped growing.
	HistoryLength int64 // WorkflowExecutionInfo.HistoryLength
	// HistorySizeBytes is WorkflowExecutionInfo.HistorySizeBytes. Read with
	// HistoryLength to decide whether a reset is futile: a reset forks inside
	// the current history, so a run at EITHER cap is reborn at it.
	HistorySizeBytes       int64
	HasPendingWorkflowTask bool // any pending workflow task (any state)
	PendingActivityCount   int  // pending activities (any state)
	PendingChildrenCount   int  // pending Temporal child workflows
	PendingNexusCount      int  // pending nexus operations
	// PendingActivities is the pending-activity census the stall watchdog
	// bounds a run's in-flight work by (stall_watchdog.go). Filled only
	// while the watchdog is on.
	PendingActivities []PendingActivity

	// WasTerminated distinguishes a hard TERMINATE from the other closed
	// statuses that also map to Failed (FAILED, TIMED_OUT). It matters
	// because a terminate is the one closure the workflow itself can never
	// report: the worker receives no further workflow task, so no completion
	// handler, no status activity and no WorkflowError activity ever runs.
	WasTerminated bool
	// CloseStatus is Temporal's own status for the execution, before it is
	// mapped onto ours: what tells a TERMINATE or a TIMED_OUT — after which no
	// workflow code ran — from a FAILED, which ran its own completion.
	CloseStatus enums.WorkflowExecutionStatus
}

// quiescent reports whether the workflow is in the progress watchdog's
// suspicious shape: Temporal says RUNNING but there is NOTHING in flight —
// no pending workflow task, activities, children, or nexus operations. A
// workflow doing legitimate slow work always has a pending something (a slow
// LLM call is a pending activity; a fired timer becomes a pending workflow
// task). The only legitimate quiescent workflows are signal-parked waits,
// which observeProgress excludes via their DB wait markers.
func (s *TemporalWorkflowState) quiescent() bool {
	return s.IsRunning &&
		!s.HasStuckTask && !s.HasWedgedWorkflowTask &&
		!s.HasPendingWorkflowTask &&
		s.PendingActivityCount == 0 &&
		s.PendingChildrenCount == 0 &&
		s.PendingNexusCount == 0
}

// ReconciliationResult contains the result of reconciling a single workflow
type ReconciliationResult struct {
	WorkflowID       string
	ChatID           string
	DBStatus         db.WorkflowStatus
	TemporalStatus   db.WorkflowStatus
	WasStale         bool // True if DB status was updated
	NeedsRecovery    bool // True if workflow is lost and needs user action
	RecoveredByReset bool // True if a stuck task was recovered via workflow reset
	ProgressStalled  bool // True if a confirmed progress stall was terminated + marked failed
	// StallTerminated: the stall watchdog (enforce) stopped this execution.
	StallTerminated bool
	Error           error
}

// passStats aggregates anomaly counts for one reconcile pass so
// ReconcileRunningWorkflows can emit a single summary line (and stay silent
// on clean passes).
type passStats struct {
	mu     sync.Mutex
	counts map[string]int
}

func (s *passStats) record(class string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counts == nil {
		s.counts = make(map[string]int)
	}
	s.counts[class]++
}

// snapshot returns the total anomaly count and a stable "class=n" summary.
func (s *passStats) snapshot() (total int, summary string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.counts) == 0 {
		return 0, ""
	}
	parts := make([]string, 0, len(s.counts))
	for class, n := range s.counts {
		parts = append(parts, fmt.Sprintf("%s=%d", class, n))
		total += n
	}
	sort.Strings(parts)
	return total, strings.Join(parts, " ")
}

// recordAnomaly increments the Prometheus anomaly counter for the class and
// adds it to the per-pass summary. Callers pair every recordAnomaly with a
// context-rich ERROR log (an issue in forge's ClickStack —
// these classes are actionable and must never be suppressed).
func (r *Reconciler) recordAnomaly(stats *passStats, class string) {
	observability.ReconcilerAnomaliesTotal.WithLabelValues(class).Inc()
	if stats != nil {
		stats.record(class)
	}
}

// reportSuppressedIntervention is the single place the three destructive
// paths say "this condition is confirmed, and I am doing nothing about it"
// (see ReconcilerConfig.Interventions for why the default is off). No
// Temporal call, no status write, no chat message, and no anomaly counter for
// the action classes — a suppressed action is not an action, and counting it
// would make the dashboards claim terminations that never happened.
//
// latch is the per-streak once-only guard from the path's own observation map
// (latchStuckDisabledLog / latchProgressDisabledLog). It returns true only the
// first time a streak reports suppression, so a condition that persists for
// hours logs once instead of on every 30s pass.
func (r *Reconciler) reportSuppressedIntervention(wf *db.Workflow, wouldHave string, latch func(string) bool, details ...any) {
	if !latch(wf.ID) {
		return
	}
	kv := append([]any{"workflowID", wf.ID, "chatID", wf.ChatID}, details...)
	logging.Warn("[Reconciler] Intervention disabled: "+wouldHave, kv...)
}

// latchStuckDisabledLog claims the once-per-streak suppression log for a
// stuck/wedged observation. A missing entry reads as "log it": the streak
// state is gone, so this is the first report of whatever follows.
func (r *Reconciler) latchStuckDisabledLog(workflowID string) bool {
	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()
	obs := r.stuckObservations[workflowID]
	if obs == nil {
		return true
	}
	if obs.disabledLogged {
		return false
	}
	obs.disabledLogged = true
	return true
}

// latchProgressDisabledLog is latchStuckDisabledLog for the progress-watchdog
// streak.
func (r *Reconciler) latchProgressDisabledLog(workflowID string) bool {
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	obs := r.progressObservations[workflowID]
	if obs == nil {
		return true
	}
	if obs.disabledLogged {
		return false
	}
	obs.disabledLogged = true
	return true
}

// pollerState lazily caches DescribeTaskQueue results for a single reconcile
// pass, so a pass makes at most one poller check (one call per task queue
// type) no matter how many workflows are stuck.
type pollerState struct {
	mu              sync.Mutex
	fetched         bool
	workflowPollers bool
	activityPollers bool
	err             error
}

// pollersActive reports whether the reconciler's task queue has active
// pollers for the given stuck task type ("workflow" or "activity"). Results
// are fetched once per reconcile pass and cached. A poller only counts as
// active if it polled within rtemporal.PollerRecencyWindow (Temporal lists
// pollers for ~5 minutes after their last poll, so a freshly-dead worker is
// still listed).
func (r *Reconciler) pollersActive(ctx context.Context, ps *pollerState, taskType string) (bool, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if !ps.fetched {
		ps.fetched = true
		ps.workflowPollers, ps.err = r.queryPollers(ctx, enums.TASK_QUEUE_TYPE_WORKFLOW)
		if ps.err == nil {
			ps.activityPollers, ps.err = r.queryPollers(ctx, enums.TASK_QUEUE_TYPE_ACTIVITY)
		}

		// One summary log line per pass (not per workflow).
		switch {
		case ps.err != nil:
			logging.WarnContext(ctx, "[Reconciler] Failed to check task queue pollers - skipping stuck-task handling this pass",
				"taskQueue", r.taskQueue,
				"error", ps.err,
			)
		case !ps.workflowPollers || !ps.activityPollers:
			logging.InfoContext(ctx, "[Reconciler] Task queue has no active pollers - worker down or rebuilding, skipping stuck-task handling this pass",
				"taskQueue", r.taskQueue,
				"workflowPollers", ps.workflowPollers,
				"activityPollers", ps.activityPollers,
			)
		}
	}

	if ps.err != nil {
		return false, ps.err
	}
	// "activity" gates on activity pollers; "workflow" and the wedged-
	// workflow-task class both gate on workflow pollers.
	if taskType == "activity" {
		return ps.activityPollers, nil
	}
	return ps.workflowPollers, nil
}

// queryPollers returns whether the task queue has at least one recently
// active poller of the given type.
func (r *Reconciler) queryPollers(ctx context.Context, taskQueueType enums.TaskQueueType) (bool, error) {
	return rtemporal.HasActivePoller(ctx, r.tempClient, r.taskQueue, taskQueueType, time.Now())
}

// getTemporalWorkflowState queries Temporal for the actual workflow state.
// Returns state with Exists=false if workflow not found.
// Also detects stuck activities that have been in "Scheduled" state too long.
func (r *Reconciler) getTemporalWorkflowState(ctx context.Context, workflowID string) (*TemporalWorkflowState, error) {
	descResp, err := rtemporal.DescribeExecution(ctx, r.tempClient, workflowID, "")
	if err != nil {
		// Check if it's a "not found" error
		errStr := err.Error()
		if strings.Contains(errStr, "not found") || strings.Contains(errStr, "NotFound") {
			return &TemporalWorkflowState{Exists: false}, nil
		}
		// Unexpected error - return it
		return nil, fmt.Errorf("failed to query Temporal: %w", err)
	}

	if descResp == nil || descResp.WorkflowExecutionInfo == nil {
		return &TemporalWorkflowState{Exists: false}, nil
	}

	execStatus := descResp.WorkflowExecutionInfo.Status
	runID := ""
	if descResp.WorkflowExecutionInfo.Execution != nil {
		runID = descResp.WorkflowExecutionInfo.Execution.RunId
	}

	// Map Temporal status to our status
	var mappedStatus db.WorkflowStatus
	isRunning := false
	wasTerminated := false
	switch execStatus {
	case enums.WORKFLOW_EXECUTION_STATUS_RUNNING:
		mappedStatus = db.Active()
		isRunning = true
	case enums.WORKFLOW_EXECUTION_STATUS_COMPLETED:
		mappedStatus = db.Completed()
	case enums.WORKFLOW_EXECUTION_STATUS_FAILED, enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT,
		enums.WORKFLOW_EXECUTION_STATUS_TERMINATED:
		// TERMINATED = system/operator kill → Failed (resumable at position).
		// Only CANCELED (user cancel) maps to Cancelled.
		mappedStatus = db.Failed()
		wasTerminated = execStatus == enums.WORKFLOW_EXECUTION_STATUS_TERMINATED
	case enums.WORKFLOW_EXECUTION_STATUS_CANCELED:
		mappedStatus = db.Cancelled()
	case enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW:
		// Workflow continued - treat as running since there's a new run
		mappedStatus = db.Active()
		isRunning = true
	default:
		// Unknown status - treat as completed to allow starting fresh
		logging.WarnContext(ctx, "[Reconciler] Unknown Temporal workflow status",
			"workflowID", workflowID,
			"status", execStatus.String(),
		)
		mappedStatus = db.Completed()
	}

	state := &TemporalWorkflowState{
		Exists:        true,
		Status:        mappedStatus,
		RunID:         runID,
		IsRunning:     isRunning,
		WasTerminated: wasTerminated,
		CloseStatus:   execStatus,
	}

	// Check for stuck tasks (only if workflow is running)
	// A task is "stuck" if it's in Scheduled state for longer than the threshold.
	// This indicates the task was lost (not in the task queue) and needs recovery.
	if isRunning {
		now := time.Now()

		// Progress-watchdog inputs: history growth + pending-work census.
		state.HistoryLength = descResp.WorkflowExecutionInfo.HistoryLength
		state.HistorySizeBytes = descResp.WorkflowExecutionInfo.HistorySizeBytes
		state.HasPendingWorkflowTask = descResp.PendingWorkflowTask != nil
		state.PendingActivityCount = len(descResp.PendingActivities)
		state.PendingChildrenCount = len(descResp.PendingChildren)
		state.PendingNexusCount = len(descResp.PendingNexusOperations)
		if r.stallMode != StallWatchdogOff {
			state.PendingActivities = pendingActivitiesOf(descResp.PendingActivities)
		}

		// Wedge check FIRST: a workflow task with a high attempt count is
		// being dispatched over and over. It must not be classified as merely
		// "stuck in Scheduled" — the stuck path recovers via reset, which is
		// useless for a wedge (replay re-diverges).
		//
		// The attempt count alone cannot say WHY the task keeps coming back:
		// it climbs the same way for a task that TIMES OUT on an overloaded
		// host (slow, and it gets through — the 2026-09-29 false wedge) and
		// for one that FAILS because the code cannot replay the history
		// (stuck forever — chats 97654413 and 3f03dc31 after the 2026-10-09
		// deploy). The history records which, so it is read here, and only a
		// recorded deterministic failure is a wedge.
		//
		// A streak already being watched is read below the threshold too: a
		// signal that lands on a failing run (the user sending "continue"
		// again) starts a fresh, recorded task at attempt 1, and that is not
		// the run recovering.
		if pwt := descResp.PendingWorkflowTask; pwt != nil && r.wedgeAttemptThreshold > 0 &&
			(pwt.Attempt >= int32(r.wedgeAttemptThreshold) || r.watchingWedge(workflowID)) {
			state.WedgedTaskAttempt = pwt.Attempt
			outcome, err := v2workflow.LatestWorkflowTaskOutcome(ctx, r.tempClient.WorkflowService(), r.namespace, workflowID, runID)
			if err != nil {
				logging.WarnContext(ctx, "[Reconciler] Could not read why a workflow task keeps retrying; not treating it as wedged this pass",
					"workflowID", workflowID,
					"attempt", pwt.Attempt,
					"error", err,
				)
				return state, nil
			}
			state.WedgeOutcome = outcome
			state.HasWedgedWorkflowTask = outcome.FailsDeterministically()

			logging.DebugContext(ctx, "[Reconciler] Observed a repeatedly retried workflow task",
				"workflowID", workflowID,
				"attempt", pwt.Attempt,
				"taskState", pwt.State.String(),
				"lastOutcome", outcome.EventType.String(),
				"cause", outcome.Cause.String(),
				"wedged", state.HasWedgedWorkflowTask,
			)
			return state, nil
		}

		// First check for stuck workflow task (higher priority - workflow can't proceed without it)
		if descResp.PendingWorkflowTask != nil {
			pwt := descResp.PendingWorkflowTask
			if pwt.State == enums.PENDING_WORKFLOW_TASK_STATE_SCHEDULED {
				scheduledTime := pwt.ScheduledTime.AsTime()
				stuckDuration := now.Sub(scheduledTime)

				if stuckDuration > r.stuckActivityThreshold {
					state.HasStuckTask = true
					state.StuckTaskType = "workflow"
					state.StuckTaskScheduled = scheduledTime
					state.StuckDuration = stuckDuration

					// Debug: this fires every pass while a task waits (e.g.
					// during a worker rebuild); action-time logs are louder.
					logging.DebugContext(ctx, "[Reconciler] Observed workflow task in Scheduled state past threshold",
						"workflowID", workflowID,
						"scheduledTime", scheduledTime,
						"stuckDuration", stuckDuration,
					)
				}
			}
		}

		// Then check for stuck activities (if no stuck workflow task)
		if !state.HasStuckTask && len(descResp.PendingActivities) > 0 {
			for _, pa := range descResp.PendingActivities {
				// Only check activities in "Scheduled" state (not yet started by a worker)
				if pa.State == enums.PENDING_ACTIVITY_STATE_SCHEDULED {
					scheduledTime := pa.ScheduledTime.AsTime()
					stuckDuration := now.Sub(scheduledTime)

					if stuckDuration > r.stuckActivityThreshold {
						state.HasStuckTask = true
						state.StuckTaskType = "activity"
						state.StuckActivityID = pa.ActivityId
						state.StuckActivityType = pa.ActivityType.GetName()
						state.StuckTaskScheduled = scheduledTime
						state.StuckDuration = stuckDuration

						// Debug: fires every pass while a task waits; see above.
						logging.DebugContext(ctx, "[Reconciler] Observed activity in Scheduled state past threshold",
							"workflowID", workflowID,
							"activityID", pa.ActivityId,
							"activityType", pa.ActivityType.GetName(),
							"scheduledTime", scheduledTime,
							"stuckDuration", stuckDuration,
						)
						break // Only report the first stuck activity
					}
				}
			}
		}
	}

	return state, nil
}

// ReconcileWorkflow reconciles a single workflow's status with Temporal.
// Returns a ReconciliationResult with details about what was found/fixed.
func (r *Reconciler) ReconcileWorkflow(ctx context.Context, wf *db.Workflow) *ReconciliationResult {
	return r.reconcileWorkflow(ctx, wf, &pollerState{}, &passStats{})
}

// reconcileWorkflow is ReconcileWorkflow with an explicit per-pass poller
// cache (so ReconcileRunningWorkflows performs at most one poller check per
// pass regardless of how many workflows it reconciles) and a per-pass anomaly
// aggregator for the end-of-pass summary line.
func (r *Reconciler) reconcileWorkflow(ctx context.Context, wf *db.Workflow, pollers *pollerState, stats *passStats) *ReconciliationResult {
	ctx = r.scope(ctx, wf.ChatID, wf.Thread, wf.ID)
	result := &ReconciliationResult{
		WorkflowID: wf.ID,
		ChatID:     wf.ChatID,
		DBStatus:   wf.Status,
	}

	// Skip child/inline workflows - they don't have their own Temporal workflow.
	// Inline workflows (spawns, thread forks) run within their parent's Temporal
	// execution context and don't exist as separate Temporal workflows. Querying
	// Temporal for their IDs would return "not found" and incorrectly mark them
	// as "lost". Their lifecycle is managed by their parent workflow.
	if wf.ParentID != nil {
		return result
	}

	// Reconcile workflows that can drift against Temporal state:
	// - running: should usually map directly to Temporal running/terminal states
	// - paused: may become stale if Temporal execution is gone/terminal
	if wf.Status != db.Active() && wf.Status != db.Paused() {
		return result
	}

	// Query Temporal for actual state
	temporalState, err := r.getTemporalWorkflowState(ctx, wf.ID)
	if err != nil {
		result.Error = err
		return result
	}

	if !temporalState.Exists {
		// Workflow not in Temporal (expired/lost) — repair DB status
		swapped, err := r.swapStatus(ctx, wf, db.Completed(), temporalState.RunID)
		if err != nil {
			result.Error = fmt.Errorf("failed to mark lost workflow as completed: %w", err)
			return result
		}
		if !swapped {
			return result // another reconciler already handled this
		}

		// ERROR (an issue): the DB believed this workflow was live but
		// Temporal has no record of it — state was silently lost somewhere.
		logging.ErrorContext(ctx, "[Reconciler] Workflow not found in Temporal, marked as completed",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"dbStatus", wf.Status,
		)
		r.recordAnomaly(stats, anomalyLostWorkflowRepaired)

		// This root workflow just moved to Completed here rather than via the
		// authoritative WorkflowStatus activity, so transition the chat to any
		// declared transition_to target (idempotent no-op if the activity did).
		r.transitionChatOnCompletion(ctx, wf)

		result.TemporalStatus = db.Completed()
		result.WasStale = true
		result.NeedsRecovery = true

		return result
	}

	result.TemporalStatus = temporalState.Status

	// Any pass that finds the workflow NOT stuck/wedged clears its debounce
	// state: the tracked task was picked up (or completed), so a later stuck
	// observation starts a fresh confirmation window. A wedged task keeps its
	// streak for PAUSED workflows too — the wedge detector below handles
	// paused executions (a wedged replay can never process its resume) — but
	// the stuck-task path stays running-only, so a paused stuck observation
	// still clears.
	notWedgedOrStuck := !temporalState.HasStuckTask && !temporalState.HasWedgedWorkflowTask
	pausedForWedge := wf.Status == db.Paused() && temporalState.HasWedgedWorkflowTask
	if notWedgedOrStuck || (wf.Status != db.Active() && !pausedForWedge) {
		r.clearStuckObservation(wf.ID)
	}

	// Progress-watchdog bookkeeping: only a RUNNING workflow in the quiescent
	// shape accumulates a stall streak; any other pass resets it. Note that
	// PAUSED workflows never accumulate — pause (user pause, retry-exhaustion
	// self-pause, daemon-offline circuit breaker) always marks the DB status
	// paused, so the user is not awaiting progress.
	suspicious := wf.Status == db.Active() && temporalState.quiescent()
	if !suspicious {
		r.clearProgressObservation(wf.ID)
	}

	// Stall watchdog (off unless reconciler.stall_watchdog says otherwise):
	// a running run with nothing in flight that parks it and no progress
	// past its threshold. See stall_watchdog.go.
	if r.watchStall(ctx, wf, temporalState, pollers, stats) {
		result.StallTerminated = true
		result.WasStale = true
		return result
	}

	// Wedged workflow task: the workflow task is dispatched and fails over
	// and over (attempt count climbing) — every signal lands in a black hole
	// and the workflow can never make progress. Confirmed by evidence rather
	// than by a wall-clock debounce: the history records a deterministic
	// failure, and a worker polling now has failed the task again since this
	// process first saw it (observeWedge). That takes one retry — about a
	// minute for a freshly diverged run — where the old 3-pass, 3-minute
	// window plus an attempt threshold of 5 took ten minutes or more.
	// Recovery for this class deliberately does NOT reset: for the dominant
	// cause (non-deterministic replay after a code update) replay re-diverges
	// no matter where we reset to. Instead: terminate with a clear reason,
	// mark failed in the DB (which routes the next user message into
	// resume-at-position), and tell the user how to continue.
	//
	// PAUSED workflows are included: a paused execution whose replay wedges
	// (deploy changes determinism while it is parked) can never process its
	// resume signal — without this it retries the workflow task forever and
	// the chat is permanently unrecoverable. A healthy paused workflow has NO
	// pending workflow task, so it can never trip this detector.
	//
	// Unlike the stuck-task and progress-stall paths this acts by default,
	// with ReconcilerConfig.Interventions off. HasWedgedWorkflowTask is only
	// set when the run's history records a failure that every retry
	// repeats, which is the distinction the 2026-09-29 incident asked for
	// before this path could be trusted again: a task that merely times out
	// never sets it. Leaving a confirmed wedge alone is not cautious — the
	// chat reads "active" with nothing running until someone notices.
	if temporalState.HasWedgedWorkflowTask &&
		(wf.Status == db.Active() || wf.Status == db.Paused()) {
		if !r.observeWedge(ctx, wf, temporalState, pollers) {
			// Pollers absent, or no worker has failed the task again since
			// the streak began.
			return result
		}
		r.recoverWedgedWorkflow(ctx, wf, temporalState, stats, result)
		return result
	}

	// Check for stuck task (workflow task or activity). A task sitting in
	// Scheduled state usually means the worker is down or rebuilding — in
	// that case Temporal re-dispatches it as soon as a worker returns, and
	// the reconciler must do nothing. Only a task that stays Scheduled
	// while the task queue has active pollers, across the debounce window,
	// is treated as lost and recovered.
	if temporalState.HasStuckTask && wf.Status == db.Active() {
		if !r.observeTask(ctx, wf, temporalState.StuckTaskType, temporalState.StuckActivityID, pollers) {
			// Not yet confirmed (pollers absent, or debounce still counting).
			return result
		}

		if !r.interventions {
			// Interventions disabled (the default — see
			// ReconcilerConfig.Interventions). Report once per streak and
			// fall through so the status-drift repairs below still run.
			r.reportSuppressedIntervention(wf, "would have reset or terminated stuck workflow",
				r.latchStuckDisabledLog,
				"stuckTaskType", temporalState.StuckTaskType,
				"stuckActivityID", temporalState.StuckActivityID,
				"stuckDuration", temporalState.StuckDuration,
			)
			return result
		}

		// Confirmed: the task stayed Scheduled across the debounce window
		// with active pollers — it was lost (e.g. worker died mid-dispatch
		// and the queue entry is gone). Recover by resetting the workflow
		// to just before the lost task was scheduled: Temporal replays and
		// re-issues it, and the workflow simply continues.
		//
		// Bounded guard: a workflow that keeps re-sticking at the same point
		// without forward progress (a deterministic problem reset cannot fix)
		// must not be reset forever. Once the guard gives up, skip the reset and
		// go straight to terminate + mark failed (routing the next user message
		// to the coarse restart, which runs current code with no old history).
		//
		// A run at Temporal's history cap is never reset either: the reset
		// forks from inside the oversized history, so the new run is born at
		// the cap and is terminated again within a few events. Same fallback
		// as the guard — terminate + mark failed, so the next user message
		// takes the coarse restart with an empty history.
		resetSkippedByHistoryLimit := v2workflow.HistoryAtLimit(temporalState.HistoryLength, temporalState.HistorySizeBytes)
		resetSkippedByGuard := !resetSkippedByHistoryLimit && !r.resetGuard.Allow(wf.ID, temporalState.HistoryLength)
		if !resetSkippedByGuard && !resetSkippedByHistoryLimit {
			if err := r.recoverStuckWorkflowByReset(ctx, wf, temporalState); err == nil {
				r.resetGuard.Record(wf.ID, temporalState.HistoryLength)
				r.clearStuckObservation(wf.ID)
				r.recordAnomaly(stats, anomalyStuckReset)
				result.RecoveredByReset = true
				return result
			} else { //nolint:revive // keep err scoped to the recovery attempt
				logging.WarnContext(ctx, "[Reconciler] Workflow reset failed - falling back to terminate",
					"error", err,
					"workflowID", wf.ID,
					"chatID", wf.ChatID,
					"stuckTaskType", temporalState.StuckTaskType,
					"stuckActivityID", temporalState.StuckActivityID,
				)
			}
		}

		terminateDetail := "reset recovery failed"
		if resetSkippedByHistoryLimit {
			terminateDetail = "at Temporal's history limit (reset would fork inside the oversized history)"
			logging.ErrorContext(ctx, "[Reconciler] Stuck workflow is at Temporal's history limit - terminating instead of resetting",
				"workflowID", wf.ID,
				"chatID", wf.ChatID,
				"historyLength", temporalState.HistoryLength,
				"historySizeBytes", temporalState.HistorySizeBytes,
			)
			r.recordAnomaly(stats, anomalyResetFailedTerminated)
		} else if resetSkippedByGuard {
			terminateDetail = "reset-attempt guard exhausted (repeated resets made no progress)"
			logging.ErrorContext(ctx, "[Reconciler] Reset-attempt guard exhausted for stuck workflow - terminating and marking as failed",
				"workflowID", wf.ID,
				"chatID", wf.ChatID,
				"stuckTaskType", temporalState.StuckTaskType,
				"resetAttempts", r.resetGuard.Attempts(wf.ID),
			)
			r.recordAnomaly(stats, anomalyResetAttemptsExhausted)
		} else {
			logging.ErrorContext(ctx, "[Reconciler] Workflow is stuck and reset failed - terminating and marking as failed",
				"workflowID", wf.ID,
				"chatID", wf.ChatID,
				"stuckTaskType", temporalState.StuckTaskType,
				"stuckActivityID", temporalState.StuckActivityID,
				"stuckActivityType", temporalState.StuckActivityType,
				"stuckDuration", temporalState.StuckDuration,
			)
			r.recordAnomaly(stats, anomalyResetFailedTerminated)
		}
		r.resetGuard.Clear(wf.ID)

		// Terminate the stuck workflow in Temporal so it's no longer "running"
		// This prevents any confusion where DB says failed but Temporal says running
		terminateReason := fmt.Sprintf("Workflow stuck: %s task in Scheduled state for %v (%s)", temporalState.StuckTaskType, temporalState.StuckDuration, terminateDetail)
		if err := r.tempClient.TerminateWorkflow(ctx, wf.ID, "", terminateReason); err != nil {
			logging.WarnContext(ctx, "[Reconciler] Failed to terminate stuck workflow in Temporal",
				"error", err,
				"workflowID", wf.ID,
			)
			// Continue anyway - we still want to mark it failed in DB
		}
		r.clearStuckObservation(wf.ID)

		// Mark workflow as failed in DB (CAS prevents duplicate transitions)
		swapped, err := r.swapStatus(ctx, wf, db.Failed(), temporalState.RunID)
		if err != nil {
			result.Error = fmt.Errorf("failed to mark workflow as failed: %w", err)
			return result
		}
		if !swapped {
			return result // another reconciler already handled this
		}

		// Add error message to chat so user knows what happened
		// Only runs if CAS succeeded, preventing duplicate messages
		if err := r.addWorkflowErrorMessage(ctx, wf, temporalState); err != nil {
			logging.WarnContext(ctx, "[Reconciler] Failed to add error message to chat",
				"error", err,
				"workflowID", wf.ID,
			)
		}

		result.WasStale = true
		result.TemporalStatus = db.Failed()

		return result
	}

	// Progress watchdog: the cause-agnostic tripwire. The workflow is RUNNING
	// with ZERO pending work in Temporal — the shape of a silent wedge from an
	// UNKNOWN cause (every enumerated detector above requires a pending task
	// to look at). Track HistoryLength across passes; a frozen history across
	// the detection thresholds is reported (WARN + metric, no action), and
	// only after the confirmation thresholds (double detection) is the
	// workflow terminated, marked failed (checkpoint preserved — SendMessage
	// resumes at position), and the user told how to continue.
	if suspicious {
		stage, passes, elapsed := r.observeProgress(ctx, wf, temporalState)
		switch stage {
		case progressStageDetected:
			// Report only. The cause is unknown — it could still be a wait
			// class this reconciler doesn't know about — so give it a full
			// confirmation window before doing anything destructive.
			//
			// WARN, not ERROR: nothing is lost yet and nobody has to act. In
			// prod (106 detections, 2026-10-19..23) every one was a run parked
			// on a wait this watchdog does not model — a whole fleet at
			// 00:05-00:18 on 10-23 while the Claude accounts were rate-limited
			// (usage-limit timers), and long-lived chats whose spawned agents
			// sat idle for days — and each resumed on its own or on the next
			// message. The confirmed stage below is where a stall is acted on.
			logging.WarnContext(ctx, "[Reconciler] Progress stall detected: running workflow has no pending work and no history growth",
				"workflowID", wf.ID,
				"chatID", wf.ChatID,
				"historyLength", temporalState.HistoryLength,
				"passes", passes,
				"elapsed", elapsed,
				"detectPasses", r.progressStallPasses,
				"detectWindow", r.progressStallWindow,
			)
			r.recordAnomaly(stats, anomalyProgressStallDetected)

		case progressStageConfirmed:
			// Destructive action is additionally gated on live workflow
			// pollers: with the worker fleet down/rebuilding the whole system
			// is stalled for a KNOWN reason, and terminating would be wrong.
			// Unlike the stuck-task debounce, poller absence does NOT reset
			// the streak — a quiescent workflow needs no worker to make
			// progress, so the evidence stays valid; we just hold the action.
			active, pollErr := r.pollersActive(ctx, pollers, "workflow")
			if pollErr != nil || !active {
				return result
			}

			if !r.interventions {
				// Interventions disabled (the default — see
				// ReconcilerConfig.Interventions). Report once per streak
				// and fall out of the switch so the status-drift repairs
				// below still run.
				r.reportSuppressedIntervention(wf, "would have terminated stalled workflow",
					r.latchProgressDisabledLog,
					"historyLength", temporalState.HistoryLength,
					"passes", passes,
					"elapsed", elapsed,
				)
				break
			}

			logging.ErrorContext(ctx, "[Reconciler] Progress stall confirmed - terminating and marking as failed for resume",
				"workflowID", wf.ID,
				"chatID", wf.ChatID,
				"historyLength", temporalState.HistoryLength,
				"passes", passes,
				"elapsed", elapsed,
			)
			r.recordAnomaly(stats, anomalyProgressStallConfirmed)

			terminateReason := fmt.Sprintf(
				"Workflow stalled: no pending tasks and history length %d unchanged for %v across %d reconcile passes (cause unknown)",
				temporalState.HistoryLength, elapsed.Round(time.Second), passes,
			)
			if err := r.tempClient.TerminateWorkflow(ctx, wf.ID, "", terminateReason); err != nil {
				logging.WarnContext(ctx, "[Reconciler] Failed to terminate stalled workflow in Temporal",
					"error", err,
					"workflowID", wf.ID,
				)
				// Continue anyway - we still want to mark it failed in DB
			}
			r.clearProgressObservation(wf.ID)

			// Mark failed (CAS prevents duplicate transitions). Failed + kept
			// position checkpoint = the next user message resumes at position.
			swapped, err := r.swapStatus(ctx, wf, db.Failed(), temporalState.RunID)
			if err != nil {
				result.Error = fmt.Errorf("failed to mark stalled workflow as failed: %w", err)
				return result
			}
			if !swapped {
				return result // another reconciler already handled this
			}

			// Tell the user what happened and how to continue. Accurate
			// because SendMessage starts the next run in resume-at-position
			// mode for failed/terminated predecessors.
			if _, err := r.messages.SaveMessageToThread(ctx, wf.ChatID, wf.Thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), progressStallChatMessage, &wf.ID, nil, nil); err != nil {
				logging.WarnContext(ctx, "[Reconciler] Failed to add progress-stall message to chat",
					"error", err,
					"workflowID", wf.ID,
				)
			}

			result.WasStale = true
			result.ProgressStalled = true
			result.TemporalStatus = db.Failed()

			return result
		}
	}

	// Temporal has the workflow - check for status mismatch
	// Special case: DB says paused, Temporal says running = intentional pause (keep paused)
	if wf.Status == db.Paused() && temporalState.Status == db.Active() {
		// Intentional pause - don't override
		return result
	}

	// Special case: DB says paused, but Temporal says completed/failed/cancelled
	// The Temporal execution ended while paused — repair DB status.
	if wf.Status == db.Paused() && !temporalState.IsRunning {
		logging.WarnContext(ctx, "[Reconciler] Paused workflow's Temporal execution ended, repairing",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"dbStatus", wf.Status,
			"temporalStatus", temporalState.Status,
		)

		swapped, err := r.swapStatus(ctx, wf, temporalState.Status, temporalState.RunID)
		if err != nil {
			result.Error = fmt.Errorf("failed to repair paused workflow status: %w", err)
			return result
		}
		if !swapped {
			return result // another reconciler already handled this
		}

		// Same silent-death class as the general mismatch repair below: the
		// execution ended without the workflow reporting it, so nothing has
		// told the user. A parked run dying is if anything MORE surprising —
		// the user was waiting on a pause they expected to resume from.
		//
		// Unlike that repair it is not continued: a paused run is waiting
		// for the user by definition (Resume, or their next message, carries
		// it on), and starting it for them would override a pause.
		if temporalState.Status == db.Failed() {
			end := r.silentEnd(ctx, wf.ID, temporalState)
			r.logSilentEnd(stats, "[Reconciler] Paused workflow ended terminally without reporting it - notifying user", wf, end)
			r.emitSilentTerminationError(ctx, wf, end, false)
		}

		result.TemporalStatus = temporalState.Status
		result.WasStale = true

		return result
	}

	// For other mismatches, repair DB to match Temporal (source of truth).
	if wf.Status != temporalState.Status {
		logging.WarnContext(ctx, "[Reconciler] Status mismatch detected, repairing",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"dbStatus", wf.Status,
			"temporalStatus", temporalState.Status,
		)

		swapped, err := r.swapStatus(ctx, wf, temporalState.Status, temporalState.RunID)
		if err != nil {
			result.Error = fmt.Errorf("failed to repair workflow status: %w", err)
			return result
		}
		if swapped {
			result.WasStale = true
			// Drift-repaired to a terminal Completed here (not via the
			// WorkflowStatus activity) — transition the chat to any target.
			if temporalState.Status == db.Completed() {
				r.transitionChatOnCompletion(ctx, wf)
			}
			// A run that ended badly and never said so. Reaching this branch
			// with a non-Completed terminal status IS the proof: the DB still
			// read running/paused, so the workflow's own completion handler
			// never wrote its status and never emitted an error either. Tell
			// the user, since nothing else will. Cancelled is excluded — a
			// user cancel is the one terminal status the user already knows
			// about, having asked for it.
			//
			// And carry on with what the run owed: a user message it took in
			// and never answered is continued in a fresh run at the
			// checkpoint, whoever ended this one — an operator's TERMINATE
			// (chat 66a045ce, 2026-10-10, ended by hand after its replay
			// wedged), Temporal's history cap, or a failure nothing reported.
			// Before, the user was told to send their message again.
			if temporalState.Status == db.Failed() {
				end := r.silentEnd(ctx, wf.ID, temporalState)
				r.logSilentEnd(stats, "[Reconciler] Workflow ended terminally without reporting it - notifying user", wf, end)
				continued := r.continueAfterEnd(ctx, wf)
				r.emitSilentTerminationError(ctx, wf, end, continued)
				if continued {
					r.postRecoveredNote(ctx, wf)
				}
			}
		}
	}

	return result
}

// recoverWedgedWorkflow ends a run whose workflow task fails the same way on
// every attempt, as recorded in its history (see TemporalWorkflowState
// WedgeOutcome). Reset is deliberately not attempted: for the dominant cause
// (a non-deterministic replay after a code update) replay re-diverges wherever
// we fork from, and the resume path refuses to reset such a history
// (v2workflow.ErrReplayDiverged). Mutates result in place.
//
// The run ends one of two ways:
//   - a cancel is pending (the chat was archived or the run stopped while
//     the task was wedged): the owner already asked for it to stop, so it
//     ends CANCELLED, its position dropped, and nothing is said;
//   - otherwise FAILED with its position checkpoint kept, which routes the
//     next user message into a fresh run at that position, and the chat is
//     told so.
//
// Either way the subtree is ended with it: the sub-agents ran inline in the
// dead execution, and a descendant row left running keeps the chat's
// activity at RUNNING — "active" with nothing running.
func (r *Reconciler) recoverWedgedWorkflow(ctx context.Context, wf *db.Workflow, temporalState *TemporalWorkflowState, stats *passStats, result *ReconciliationResult) {
	outcome := temporalState.WedgeOutcome
	to := db.Failed()
	if outcome.CancelRequested {
		to = db.Cancelled()
	}
	logging.ErrorContext(ctx, "[Reconciler] Workflow task fails on every attempt (wedged) - terminating",
		"workflowID", wf.ID,
		"chatID", wf.ChatID,
		"attempt", temporalState.WedgedTaskAttempt,
		"cause", outcome.Cause.String(),
		"failedEventID", outcome.EventID,
		"cancelRequested", outcome.CancelRequested,
		"markAs", to.Label(),
	)
	r.recordAnomaly(stats, anomalyWedgeTerminated)

	terminateReason := fmt.Sprintf(
		"Workflow wedged: every workflow task fails with %s (attempt %d); a reset would re-diverge",
		outcome.Cause.String(), temporalState.WedgedTaskAttempt,
	)
	if err := r.tempClient.TerminateWorkflow(ctx, wf.ID, "", terminateReason); err != nil {
		logging.WarnContext(ctx, "[Reconciler] Failed to terminate wedged workflow in Temporal",
			"error", err,
			"workflowID", wf.ID,
		)
		// Continue anyway - we still want to mark it terminal in DB
	}
	r.clearStuckObservation(wf.ID)

	if outcome.CancelRequested {
		if err := r.repo.DeleteWorkflowCheckpoint(ctx, wf.ID); err != nil {
			logging.WarnContext(ctx, "[Reconciler] Failed to drop the checkpoint of a wedged run that was cancelled",
				"error", err,
				"workflowID", wf.ID,
			)
		}
	}

	// CAS prevents duplicate transitions; the subtree ends in the same commit.
	swapped, err := r.swapStatus(ctx, wf, to, temporalState.RunID)
	if err != nil {
		result.Error = fmt.Errorf("failed to mark wedged workflow as %s: %w", to.Label(), err)
		return
	}
	if !swapped {
		return // another reconciler already handled this
	}

	result.WasStale = true
	result.TemporalStatus = to
	if outcome.CancelRequested {
		return
	}

	// A message the run took in and never answered is continued now, in a
	// fresh run at the checkpoint — the user already sent it once. Only when
	// there is none (or the continuation could not start) is the user told
	// how to continue: SendMessage starts the next run in resume-at-position
	// mode for failed/terminated predecessors, and never resets a history
	// that no longer replays.
	note := wedgeInterruptedChatMessage
	if r.continueAfterEnd(ctx, wf) {
		note = recoveredContinuingChatMessage
	}
	if _, err := r.messages.SaveMessageToThread(ctx, wf.ChatID, wf.Thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), note, &wf.ID, nil, nil); err != nil {
		logging.WarnContext(ctx, "[Reconciler] Failed to add wedge interruption message to chat",
			"error", err,
			"workflowID", wf.ID,
		)
	}
}

// swapStatus is CompareAndSwapWorkflowStatus plus, in ONE transaction, the
// terminal cascade and the workflow-event outbox row. It is the only way the
// reconciler moves a run's status, so every repair it makes carries both.
//
// The reconciler is the only component that observes a run Temporal killed
// outright — no workflow code runs again, so the WorkflowStatus activity that
// normally does all of this never will.
//
//   - The cascade: a run repaired to a terminal status ends its descendant
//     workflows and every thread they own, at the run's own stop reason. Its
//     completion handler never ran, so nothing else will. Before this lived
//     here only the wedge path cascaded; the lost-run, stuck-task,
//     progress-stall and status-drift repairs moved the root alone, and the
//     next pass's reapOrphanedThreads found the stranded thread and paged
//     (chat 66a045ce, an operator terminate on 2026-10-10). Committing it with
//     the status means no pass can ever observe the root terminal and its
//     threads running.
//   - The event: a repair that moved a ROOT run to a terminal state is exactly
//     the transition a workflow_event trigger listens for. It commits with the
//     repair, or neither does, and only the pass whose CAS wins emits it.
func (r *Reconciler) swapStatus(ctx context.Context, wf *db.Workflow, to db.WorkflowStatus, temporalRunID string) (bool, error) {
	var swapped bool
	err := terminaltx.Run(ctx, r.repo, wf.ID, func(txCtx context.Context) error {
		var err error
		swapped, err = r.repo.CompareAndSwapWorkflowStatus(txCtx, wf.ID, to, wf.Status)
		if err != nil || !swapped {
			return err
		}
		if err := r.cascadeTerminalStatus(txCtx, wf.ID, to); err != nil {
			return err
		}
		if wf.ParentID != nil {
			return nil
		}
		var outcome core.RunEventOutcome
		switch to {
		case db.Completed():
			outcome = core.RunEventFinished
		case db.Failed():
			outcome = core.RunEventFailed
		default:
			return nil
		}
		_, err = runevents.EmitTerminal(txCtx, r.runEvents, runevents.Terminal{
			ChatID:       wf.ChatID,
			WorkflowID:   wf.ID,
			WorkflowName: wf.WorkflowName,
			RunID:        temporalRunID,
			Outcome:      outcome,
			Error:        reconciledFailureText(outcome),
		}, time.Now().UTC())
		return err
	})
	return swapped, err
}

// cascadeTerminalStatus ends workflowID's descendant workflows and the threads
// of its whole subtree at to's stop reason. A status that has not ended the
// run — running, or stopped only to pause — leaves the subtree alone: a
// paused run is coming back, and draining it would kill that work.
func (r *Reconciler) cascadeTerminalStatus(ctx context.Context, workflowID string, to db.WorkflowStatus) error {
	if !to.IsStopped() || to.StopReason == db.StopReasonPaused {
		return nil
	}
	if err := r.repo.CascadeTerminalStatusToDescendants(ctx, workflowID, to.StopReason); err != nil {
		return fmt.Errorf("ending the descendants of %s: %w", workflowID, err)
	}
	if err := r.repo.CascadeTerminalStatusToThreadSubtree(ctx, workflowID, to.StopReason); err != nil {
		return fmt.Errorf("ending the threads of %s: %w", workflowID, err)
	}
	return nil
}

// reconciledFailureText is the error a reconciler-repaired failure reports. The
// detailed reason (Temporal's close event) is written to the chat separately;
// this is what a workflow-event trigger sees.
func reconciledFailureText(outcome core.RunEventOutcome) string {
	if outcome != core.RunEventFailed {
		return ""
	}
	return silentTerminationSummary
}

// transitionChatOnCompletion switches the chat to the completed ROOT workflow's
// declared `transition_to` target. This covers the rare paths where the
// reconciler — not the authoritative WorkflowStatus completion activity — is what
// marks a run Completed (Temporal lost the workflow, or a terminal-status drift
// repair). Best-effort and idempotent: a normal completion already transitioned
// via the activity, so this is a no-op then. reconcileWorkflow returns early for
// child workflows (wf.ParentID != nil), so every caller here is a root workflow.
func (r *Reconciler) transitionChatOnCompletion(ctx context.Context, wf *db.Workflow) {
	to, err := handlers.TransitionChatOnCompletion(ctx, r.repo, wf.ChatID, wf.WorkflowName)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Failed to transition chat on completion",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"error", err,
		)
		return
	}
	if to != "" {
		handlers.EmitTransitionMessage(ctx, r.messages, wf.ChatID, wf.Thread, wf.ID, to)
	}
}

// observeTask records one stuck-in-Scheduled task observation and reports
// whether it is now CONFIRMED (eligible for recovery). (A wedged workflow
// task is confirmed by observeWedge instead.) Confirmation requires:
//   - active pollers on the task queue for the task's type THIS pass
//     (no pollers = worker down/rebuilding = Temporal will re-dispatch), and
//   - at least stuckConfirmationPasses consecutive poller-active passes
//     observing the SAME task, and
//   - at least stuckConfirmationWindow elapsed since first observation.
//
// The tracking entry resets whenever the task is no longer problematic, the
// task identity changes, or pollers were absent (or unknown) for a pass.
func (r *Reconciler) observeTask(ctx context.Context, wf *db.Workflow, taskType, activityID string, pollers *pollerState) bool {
	active, err := r.pollersActive(ctx, pollers, taskType)
	if err != nil || !active {
		// Worker down/rebuilding, or liveness unknown: not evidence of a
		// lost task. Reset the debounce so only uninterrupted poller-active
		// observations count. (The skip itself is logged once per pass by
		// pollersActive, not per workflow.)
		r.clearStuckObservation(wf.ID)
		return false
	}

	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()

	obs := r.stuckObservations[wf.ID]
	if obs == nil || obs.taskType != taskType || obs.activityID != activityID {
		// New task (or the task changed identity, meaning the previous one
		// made progress) — start a fresh confirmation window.
		obs = &stuckObservation{
			taskType:      taskType,
			activityID:    activityID,
			firstObserved: time.Now(),
		}
		r.stuckObservations[wf.ID] = obs
	}

	obs.passes++
	return obs.passes >= r.stuckConfirmationPasses && time.Since(obs.firstObserved) >= r.stuckConfirmationWindow
}

// observeWedge records one observation of a workflow task whose history
// records a deterministic failure (state.HasWedgedWorkflowTask) and reports
// whether it is CONFIRMED: a worker polling now has failed the task again
// since this process first saw the streak. Either of two things proves that:
//
//   - the pending task's attempt count moved past the count first observed
//     (a transient retry failed; Temporal records only the first failure of
//     a run of retries, so the count is the only trace a retry leaves), or
//   - the history records a newer WorkflowTaskFailed than the one first
//     observed (a signal — the user sending again — made the next task a
//     recorded one, starting the count again at 1, and it failed too).
//
// The recorded failure alone is evidence about the code that recorded it, not
// about the code the workers run now. The fix for a replay break ships in the
// same release as this reconciler, and Temporal backs a failing workflow task
// off to minutes between attempts, so right after that deploy every run the
// fix heals still shows a TMPRL1100 in its history — and would be killed
// before the fixed worker's first attempt healed it. Only a failure that
// happened again while this process watched is a failure of the current
// workers.
//
// Workflow pollers must be active (no pollers means no worker to fail it, and
// Temporal re-dispatches when one returns); without them the streak resets.
// There is no wall-clock window: a timing-out task never sets
// HasWedgedWorkflowTask, which is what the 2026-09-29 false wedge needed, and
// a failure repeated by a live worker cannot be outwaited.
func (r *Reconciler) observeWedge(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState, pollers *pollerState) bool {
	active, err := r.pollersActive(ctx, pollers, "workflow")
	if err != nil || !active {
		r.clearStuckObservation(wf.ID)
		return false
	}

	attempt := state.WedgedTaskAttempt
	failedEventID := state.WedgeOutcome.EventID

	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()
	obs := r.stuckObservations[wf.ID]
	if obs == nil || obs.taskType != wedgeObservationTaskType {
		r.stuckObservations[wf.ID] = &stuckObservation{
			taskType:           wedgeObservationTaskType,
			firstObserved:      time.Now(),
			passes:             1,
			wedgeAttempt:       attempt,
			wedgeFailedEventID: failedEventID,
		}
		return false
	}
	obs.passes++
	if attempt > obs.wedgeAttempt || failedEventID > obs.wedgeFailedEventID {
		return true
	}
	// A fresh recorded task restarted the count below the baseline; its
	// failure will be a newer event, and a retry after it counts from here.
	obs.wedgeAttempt = attempt
	return false
}

// watchingWedge reports whether a wedge streak is being watched for the
// workflow, so the next pass reads its history even if the attempt count fell
// below the threshold (see observeWedge).
func (r *Reconciler) watchingWedge(workflowID string) bool {
	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()
	obs := r.stuckObservations[workflowID]
	return obs != nil && obs.taskType == wedgeObservationTaskType
}

// clearStuckObservation drops the debounce entry for a workflow.
func (r *Reconciler) clearStuckObservation(workflowID string) {
	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()
	delete(r.stuckObservations, workflowID)
}

// pruneStuckObservations drops debounce entries for workflows that are no
// longer in the running set (completed/cancelled between passes), so the
// in-memory map cannot grow unboundedly.
func (r *Reconciler) pruneStuckObservations(running map[string]bool) {
	r.stuckMu.Lock()
	defer r.stuckMu.Unlock()
	for id := range r.stuckObservations {
		if !running[id] {
			delete(r.stuckObservations, id)
		}
	}
}

// progressStage is the progress watchdog's verdict for one quiescent pass.
type progressStage int

const (
	// progressStageNone: below thresholds, already reported, or excluded as a
	// legitimate user-input wait — nothing to do this pass.
	progressStageNone progressStage = iota
	// progressStageDetected: the detection thresholds were just crossed —
	// report (WARN + metric) but take no action. Returned exactly once per
	// streak.
	progressStageDetected
	// progressStageConfirmed: the confirmation thresholds (double detection)
	// have passed — the caller may act.
	progressStageConfirmed
)

// observeProgress records one quiescent-pass observation for the progress
// watchdog and returns the stage reached, plus the streak's pass count and
// wall-clock span for logging.
//
// A streak is anchored to a HistoryLength value: any growth (or shrink, e.g.
// continue-as-new/reset) starts a fresh streak, because history movement IS
// progress. Detection requires progressStallPasses consecutive quiescent
// passes spanning progressStallWindow; confirmation requires double both.
//
// Discriminator for legitimate signal-parked waits: a workflow blocked on a
// signal (ask_question / ask_user on "signal.question.<id>", tool approval on
// "signal.approval.<id>", pause on "signal.resume") has the EXACT same
// Temporal footprint as a silent wedge — RUNNING, zero pending work, frozen
// history. DescribeWorkflowExecution cannot tell them apart (blocked signal
// receives and unfired timers are invisible in the pending census). What
// distinguishes them is the durable DB wait marker each park point writes
// BEFORE parking:
//   - pause (user pause, retry-exhaustion, daemon-offline breaker) marks the
//     workflow status paused CHAT-WIDE (root row included), so it never
//     enters the running reconcile set; a paused row under a still-running
//     root (a pause writer violating that invariant) is caught by
//     awaitingUserInput as a last line of defense;
//   - ask_question/ask_user writes a pending questions row (status=1) via the
//     QuestionCreate activity, keyed by chat;
//   - tool approvals write a pending approvals row via ApprovalCreate.
//
// The DB checks run only when a threshold is being crossed (at most once per
// detection window per workflow), not on every pass. If the check errors the
// streak is frozen as-is — never report or act on unknown exclusion state.
func (r *Reconciler) observeProgress(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState) (stage progressStage, passes int, elapsed time.Duration) {
	r.progressMu.Lock()
	obs := r.progressObservations[wf.ID]
	if obs == nil || obs.historyLength != state.HistoryLength {
		// First observation, or history moved (= progress): fresh streak.
		obs = &progressObservation{
			historyLength: state.HistoryLength,
			firstObserved: time.Now(),
		}
		r.progressObservations[wf.ID] = obs
	}
	obs.passes++
	passes = obs.passes
	elapsed = time.Since(obs.firstObserved)
	crossingDetect := !obs.detected &&
		passes >= r.progressStallPasses &&
		elapsed >= r.progressStallWindow
	confirmed := passes >= progressStallConfirmMultiplier*r.progressStallPasses &&
		elapsed >= time.Duration(progressStallConfirmMultiplier)*r.progressStallWindow
	r.progressMu.Unlock()

	if !crossingDetect && !confirmed {
		return progressStageNone, passes, elapsed
	}

	// Threshold crossing: check the legitimate-wait exclusions before
	// reporting or acting.
	waiting, err := r.awaitingUserInput(ctx, wf)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Progress watchdog could not check user-input waits - holding",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"error", err,
		)
		return progressStageNone, passes, elapsed
	}
	if waiting {
		// Signal-parked on user input (question/approval): not a stall. Clear
		// the streak so a resolved wait starts fresh accounting.
		r.clearProgressObservation(wf.ID)
		return progressStageNone, passes, elapsed
	}

	if confirmed {
		return progressStageConfirmed, passes, elapsed
	}

	// Mark the detection as reported so the WARN/metric fire once per streak.
	r.progressMu.Lock()
	if cur := r.progressObservations[wf.ID]; cur != nil {
		cur.detected = true
	}
	r.progressMu.Unlock()
	return progressStageDetected, passes, elapsed
}

// awaitingUserInput reports whether the workflow's chat has a durable
// user-input wait marker: a pending question (ask_question / ask_user), a
// pending tool approval, or a paused workflow row. These are the
// signal-parked waits whose Temporal footprint is indistinguishable from a
// silent stall.
//
// The paused-row check is defense in depth: a self-pause propagates paused
// status chat-wide (root row included), which keeps the workflow out of the
// stall watchdog via the wf.Status gate. A paused NESTED row under a running
// root therefore means some pause writer violated that invariant — treat the
// chat as legitimately parked (never terminate a workflow that is parked
// waiting for signal.resume), but log it as an ERROR so the violation is
// visible instead of silently masking the watchdog.
func (r *Reconciler) awaitingUserInput(ctx context.Context, wf *db.Workflow) (bool, error) {
	questions, err := r.questions.ListPendingQuestionsByChat(ctx, wf.ChatID)
	if err != nil {
		return false, fmt.Errorf("checking pending question: %w", err)
	}
	if len(questions) > 0 {
		return true, nil
	}
	approvals, err := r.pending.ListPendingApprovalsByChat(ctx, wf.ChatID)
	if err != nil {
		return false, fmt.Errorf("checking pending approvals: %w", err)
	}
	for _, a := range approvals {
		// An informational card (an access request for a connection) waits
		// on no run: a stalled run with only that open is still stalled.
		if !a.IsInformational() {
			return true, nil
		}
	}
	chatWorkflows, err := r.repo.ListWorkflowsByChat(ctx, wf.ChatID)
	if err != nil {
		return false, fmt.Errorf("checking paused chat workflows: %w", err)
	}
	var pausedIDs []string
	for _, cw := range chatWorkflows {
		if cw.Status == db.Paused() {
			pausedIDs = append(pausedIDs, cw.ID)
		}
	}
	if len(pausedIDs) > 0 {
		logging.ErrorContext(ctx, "[Reconciler] Progress watchdog: running root workflow has paused descendant rows - treating as pause-parked, not a stall (pause writer failed to mark the root row)",
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
			"pausedWorkflowIDs", pausedIDs,
		)
		return true, nil
	}
	return false, nil
}

// clearProgressObservation drops the watchdog streak for a workflow.
func (r *Reconciler) clearProgressObservation(workflowID string) {
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	delete(r.progressObservations, workflowID)
}

// pruneProgressObservations drops watchdog streaks for workflows that are no
// longer in the running set, so the in-memory map cannot grow unboundedly.
func (r *Reconciler) pruneProgressObservations(running map[string]bool) {
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	for id := range r.progressObservations {
		if !running[id] {
			delete(r.progressObservations, id)
		}
	}
}

// recoverStuckWorkflowByReset attempts to recover a workflow whose task was
// lost by resetting it to the last workflow task completed before the stuck
// task was scheduled. Temporal truncates history there, replays, and
// re-issues the lost task; completed activities before the reset point keep
// their recorded results and signals after it are re-applied, so the
// workflow simply continues.
func (r *Reconciler) recoverStuckWorkflowByReset(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState) error {
	resetEventID, err := r.findResetPoint(ctx, wf.ID, state)
	if err != nil {
		return fmt.Errorf("finding reset point: %w", err)
	}

	resp, err := r.tempClient.ResetWorkflowExecution(ctx, &workflowservice.ResetWorkflowExecutionRequest{
		Namespace: r.namespace,
		WorkflowExecution: &commonpb.WorkflowExecution{
			WorkflowId: wf.ID,
			RunId:      state.RunID,
		},
		Reason:                    "reconciler: recovering lost task",
		WorkflowTaskFinishEventId: resetEventID,
	})
	if err != nil {
		return fmt.Errorf("resetting workflow execution: %w", err)
	}

	// ERROR (an issue) even though recovery succeeded: a task was LOST
	// from Temporal's queue, which should never happen — the repair working is
	// not a reason to hide the anomaly.
	logging.ErrorContext(ctx, "[Reconciler] Recovered stuck workflow via reset (task was lost from queue)",
		"workflowID", wf.ID,
		"chatID", wf.ChatID,
		"stuckTaskType", state.StuckTaskType,
		"stuckActivityID", state.StuckActivityID,
		"stuckActivityType", state.StuckActivityType,
		"stuckDuration", state.StuckDuration,
		"resetEventID", resetEventID,
		"newRunID", resp.GetRunId(),
	)
	return nil
}

// findResetPoint walks the workflow history and returns the event ID of the
// WorkflowTaskCompleted event to reset to:
//   - stuck activity: the last WorkflowTaskCompleted BEFORE the stuck
//     activity's ActivityTaskScheduled event (replaying that workflow task
//     re-issues the schedule command);
//   - stuck workflow task: the last WorkflowTaskCompleted in history
//     (resetting there issues a fresh workflow task).
func (r *Reconciler) findResetPoint(ctx context.Context, workflowID string, state *TemporalWorkflowState) (int64, error) {
	iter := r.tempClient.GetWorkflowHistory(ctx, workflowID, state.RunID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)

	var lastWorkflowTaskCompleted int64
	for iter.HasNext() {
		event, err := iter.Next()
		if err != nil {
			return 0, fmt.Errorf("reading workflow history: %w", err)
		}
		switch event.GetEventType() {
		case enums.EVENT_TYPE_WORKFLOW_TASK_COMPLETED:
			lastWorkflowTaskCompleted = event.GetEventId()
		case enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED:
			if state.StuckTaskType == "activity" &&
				event.GetActivityTaskScheduledEventAttributes().GetActivityId() == state.StuckActivityID {
				if lastWorkflowTaskCompleted == 0 {
					return 0, fmt.Errorf("no WorkflowTaskCompleted event before stuck activity %s", state.StuckActivityID)
				}
				return lastWorkflowTaskCompleted, nil
			}
		}
	}

	// Stuck workflow task, or the activity's scheduled event was not found
	// (history may have advanced): fall back to the last workflow task
	// completed in history.
	if lastWorkflowTaskCompleted == 0 {
		return 0, fmt.Errorf("no WorkflowTaskCompleted event found in history of workflow %s", workflowID)
	}
	return lastWorkflowTaskCompleted, nil
}

// reapOrphanedDescendants ends every running/paused workflow whose parent is
// already terminal — at the terminal ancestor's own status, so a repaired
// cancel does not read as a repaired success — and returns how many rows it
// moved.
//
// It is the one repair the per-workflow loop structurally cannot make.
// reconcileWorkflow returns immediately for any workflow with a parent_id,
// because a child's lifecycle belongs to its parent — a premise that holds only
// while the parent's terminal transition cascades to it. A TerminateWorkflow
// breaks that premise: it is a hard kill, so the workflow's completion handler
// never runs and the cascade its terminal-status activity would have performed
// never happens. Every terminate path has this
// shape — CancelChat's user cancel, and this reconciler's own wedge, stuck-task
// and progress-stall terminations. The subtree is then stranded at running (2)
// or paused (6) with nothing on any code path that will ever revisit it, and
// `workflow ps` (which filters on status alone) keeps reporting the dead rows
// as live runs next to real ones.
//
// Every caller still cascades for itself. This is the backstop that keeps one
// forgotten call site from being permanent, and it needs no Temporal lookup: a
// child of a terminal parent is dead by exactly the rule
// CascadeTerminalStatusToDescendants already enforces on the write path, read
// in the other direction.
//
// Runs BEFORE the pass lists workflows, so a row known dead is never
// adjudicated as a live one.
//
// Logged per run, at the level its end calls for — the same rule as
// reapOrphanedThreads: a run Temporal stopped outright (terminated, timed out)
// ran no code that could cascade, so the reap is the designed recovery (INFO);
// any other end means a path that could have cascaded did not (ERROR).
func (r *Reconciler) reapOrphanedDescendants(ctx context.Context, stats *passStats) (int, error) {
	reaped, err := r.repo.ReapOrphanedWorkflowDescendants(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to reap orphaned workflow descendants", err)
		return 0, fmt.Errorf("failed to reap orphaned workflow descendants: %w", err)
	}
	if len(reaped) == 0 {
		return 0, nil
	}
	for _, run := range r.groupReapedWorkflowsByRun(ctx, reaped) {
		ctx := r.scope(ctx, run.chatID, "", run.rootWorkflowID)
		closeStatus := r.runCloseStatus(ctx, run.rootWorkflowID)
		fields := []any{
			"workflowID", run.rootWorkflowID,
			"chatID", run.chatID,
			"workflowIDs", run.workflowIDs,
			"rows", len(run.workflowIDs),
			"closeStatus", closeStatusLabel(closeStatus),
		}
		if ranNoWorkflowCode(closeStatus) {
			for range run.workflowIDs {
				r.recordAnomaly(stats, anomalyOrphanDescendantReapedAfterTerminate)
			}
			logging.InfoContext(ctx, "[Reconciler] Reaped the descendants of a run Temporal stopped outright — no workflow code ran to cascade, as expected",
				fields...)
			continue
		}
		for range run.workflowIDs {
			r.recordAnomaly(stats, anomalyOrphanDescendantReaped)
		}
		logging.ErrorContext(ctx, "[Reconciler] Reaped orphaned workflow descendants — a terminal parent did not cascade",
			fields...)
	}
	return len(reaped), nil
}

// reapedWorkflowRun is the reaped descendants of one run, under its root.
type reapedWorkflowRun struct {
	rootWorkflowID string
	chatID         string
	workflowIDs    []string
}

// groupReapedWorkflowsByRun groups reaped workflows under the root of their
// run — the execution Temporal knows — in first-seen order.
func (r *Reconciler) groupReapedWorkflowsByRun(ctx context.Context, reaped []db.ReapedWorkflow) []*reapedWorkflowRun {
	var runs []*reapedWorkflowRun
	byRoot := map[string]*reapedWorkflowRun{}
	for _, wf := range reaped {
		root := r.rootWorkflowID(ctx, wf.WorkflowID)
		run := byRoot[root]
		if run == nil {
			run = &reapedWorkflowRun{rootWorkflowID: root, chatID: wf.ChatID}
			byRoot[root] = run
			runs = append(runs, run)
		}
		run.workflowIDs = append(run.workflowIDs, wf.WorkflowID)
	}
	return runs
}

// reapOrphanedThreads is reapOrphanedDescendants' thread-lifecycle
// counterpart: it ends every thread whose owning workflow is already
// terminal, at the workflow's status, and returns how many rows it moved.
//
// threads.status is written only by ThreadStatusActivity on the live path,
// and by the direct-cascade calls added alongside every
// CascadeTerminalStatusToDescendants call site
// (CascadeTerminalStatusToThreadSubtree, queries/threads.sql). A write path
// that forgets that second call — or dies between the two activities on the
// live path — strands the thread at running (2) / paused (6) forever,
// exactly as an unforgotten workflow cascade strands a workflow descendant.
// Measured on the live DB before this fix existed: 288 threads stranded this
// way (see dev-docs/incidents/2026-08-12-spawn-history-cap.md), which also made
// their own orphaned mailboxes invisible to
// ListThreadsWithOrphanedAgentMessages (it only matches threads already in a
// terminal status) — so this backstop is what makes that sweep reachable at
// all for a thread stuck this way.
//
// Runs in the same backstop position as reapOrphanedDescendants, immediately
// after it: a workflow reaped there becomes exactly the condition this reaps,
// so running this second lets both repairs land in the same pass instead of
// leaving the thread stranded until the next one.
//
// Whether a reap is a bug depends on how the run ended, so each reaped run is
// looked up in Temporal and logged at its own level:
//   - Terminated or timed out: Temporal stopped the run without executing any
//     more workflow code, so nothing could cascade. The reap is the designed
//     recovery and is logged at INFO. (Every repair that observes such a run
//     now cascades in the same commit — see swapStatus — so even this is
//     rare; the terminate itself, when it is a fault, is reported where it is
//     observed, as silent_terminal_drift.)
//   - Anything else: workflow code ran to an end (or the run's end is
//     unknown), and a path that could have cascaded did not. That is a real
//     cascade bug, logged at ERROR so it pages.
func (r *Reconciler) reapOrphanedThreads(ctx context.Context, stats *passStats) (int, error) {
	reaped, err := r.repo.ReapOrphanedThreads(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to reap orphaned threads", err)
		return 0, fmt.Errorf("failed to reap orphaned threads: %w", err)
	}
	if len(reaped) == 0 {
		return 0, nil
	}
	for _, run := range r.groupReapedThreadsByRun(ctx, reaped) {
		ctx := r.scope(ctx, run.chatID, "", run.rootWorkflowID)
		closeStatus := r.runCloseStatus(ctx, run.rootWorkflowID)
		fields := []any{
			"workflowID", run.rootWorkflowID,
			"chatID", run.chatID,
			"threadIDs", run.threadIDs,
			"threadWorkflowIDs", run.threadWorkflowIDs,
			"rows", len(run.threadIDs),
			"closeStatus", closeStatusLabel(closeStatus),
		}
		if len(run.threadIDs) == 1 {
			fields = append(fields, "threadID", run.threadIDs[0])
		}
		if ranNoWorkflowCode(closeStatus) {
			for range run.threadIDs {
				r.recordAnomaly(stats, anomalyOrphanThreadReapedAfterTerminate)
			}
			logging.InfoContext(ctx, "[Reconciler] Reaped the threads of a run Temporal stopped outright — no workflow code ran to cascade, as expected",
				fields...)
			continue
		}
		for range run.threadIDs {
			r.recordAnomaly(stats, anomalyOrphanThreadReaped)
		}
		logging.ErrorContext(ctx, "[Reconciler] Reaped orphaned threads — a terminal workflow did not cascade to its thread",
			fields...)
	}
	return len(reaped), nil
}

// reapedRun is the reaped threads of one run: everything under one root
// workflow, which is the unit Temporal executes and the unit that ended.
type reapedRun struct {
	rootWorkflowID    string
	chatID            string
	threadIDs         []string
	threadWorkflowIDs []string
}

// groupReapedThreadsByRun groups reaped threads under the root workflow of
// their run, in first-seen order. A spawned agent's thread belongs to a child
// workflow row that never existed in Temporal; its run is its root's.
func (r *Reconciler) groupReapedThreadsByRun(ctx context.Context, reaped []db.ReapedThread) []*reapedRun {
	var runs []*reapedRun
	byRoot := map[string]*reapedRun{}
	roots := map[string]string{} // workflow id -> root, memoised across rows
	for _, thread := range reaped {
		root, ok := roots[thread.WorkflowID]
		if !ok {
			root = r.rootWorkflowID(ctx, thread.WorkflowID)
			roots[thread.WorkflowID] = root
		}
		run := byRoot[root]
		if run == nil {
			run = &reapedRun{rootWorkflowID: root, chatID: thread.ChatID}
			byRoot[root] = run
			runs = append(runs, run)
		}
		run.threadIDs = append(run.threadIDs, thread.ThreadID)
		run.threadWorkflowIDs = append(run.threadWorkflowIDs, thread.WorkflowID)
	}
	return runs
}

// maxWorkflowDepth bounds the parent walk. Spawn depth is capped far below
// this; the bound only keeps a corrupt parent cycle from spinning.
const maxWorkflowDepth = 64

// rootWorkflowID walks workflowID's parents to the root. A row it cannot load
// ends the walk there: the deepest id known is the best answer available, and
// classifying the reap must never fail the pass.
func (r *Reconciler) rootWorkflowID(ctx context.Context, workflowID string) string {
	id := workflowID
	for range maxWorkflowDepth {
		wf, err := r.workflows.LoadWorkflow(ctx, id)
		if err != nil || wf == nil || wf.ParentID == nil || *wf.ParentID == "" {
			return id
		}
		id = *wf.ParentID
	}
	return id
}

// runCloseStatus is how Temporal says the latest run of workflowID ended, or
// UNSPECIFIED when it cannot say (no client, not found, describe failed).
func (r *Reconciler) runCloseStatus(ctx context.Context, workflowID string) enums.WorkflowExecutionStatus {
	if r.tempClient == nil {
		return enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED
	}
	resp, err := rtemporal.DescribeExecution(ctx, r.tempClient, workflowID, "")
	if err != nil || resp.GetWorkflowExecutionInfo() == nil {
		return enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED
	}
	return resp.GetWorkflowExecutionInfo().GetStatus()
}

// ranNoWorkflowCode reports whether Temporal ended the run without executing
// any more of its code — the closes no completion handler can observe, so the
// ones a missing cascade is expected after.
func ranNoWorkflowCode(status enums.WorkflowExecutionStatus) bool {
	switch status {
	case enums.WORKFLOW_EXECUTION_STATUS_TERMINATED, enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
		return true
	default:
		return false
	}
}

// closeStatusLabel renders a close status for the log: "Terminated",
// "Completed", ..., or "unknown" when Temporal could not say.
func closeStatusLabel(status enums.WorkflowExecutionStatus) string {
	if status == enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED {
		return "unknown"
	}
	return status.String()
}

// repairStrandedSpawnToolCalls closes spawn tool calls whose child workflow has
// reached a terminal status but which never received a result, and returns how
// many it repaired.
//
// executeSpawnInline writes the child's terminal workflow status and the
// parent's tool-call result as two separate activities. A worker that dies
// between them leaves the child correctly recorded as finished while the
// parent's call stays at pending/executing forever, so the parent blocks on a
// sub-agent that is already over and the sub-agent's work is silently dropped.
//
// Nothing else revisits these rows. Cleanup makes exactly this repair — and
// callIsStillLive already consults exactly this evidence — but it only runs
// when a workflow reaches an abnormal terminal path, and it is scoped to the
// ENDING workflow's own thread. A stranded spawn call belongs to the PARENT's
// thread, and the parent is typically still alive, so the row sits outside
// every scope Cleanup can reach. Observed on real data: a child failed at
// 22:16:54 (a worker restart appears in the logs at 22:08) and the parent's
// spawn call was still "executing" 49 hours later.
//
// Deliberately mirrors reapOrphanedDescendants: same backstop role, same
// durable evidence, same fail-closed direction. The query never returns a call
// whose child is still running or paused, because fabricating a failure for a
// live spawn writes a lie into conversation history that the model then reads
// as fact and no later pass can distinguish from a real result. A missing
// result is recoverable; an invented one is not.
//
// The synthesized result is the same InterruptedToolResultContent every other
// repair path writes, so a spawn repaired here is indistinguishable from one
// repaired by Cleanup — including its instruction to verify effects before
// re-running.
func (r *Reconciler) repairStrandedSpawnToolCalls(ctx context.Context, stats *passStats) (int, error) {
	stranded, err := r.toolCalls.ListStrandedSpawnToolCalls(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to list stranded spawn tool calls", err)
		return 0, fmt.Errorf("failed to list stranded spawn tool calls: %w", err)
	}
	if len(stranded) == 0 {
		return 0, nil
	}

	repaired := 0
	for _, call := range stranded {
		ctx := r.scope(ctx, call.ChatID, "", derefString(call.ChildWorkflowID))
		now := time.Now().UTC()
		if err := r.repo.UpsertToolCallResult(ctx, call.ChatID, &db.ToolCallResult{
			ToolCallID: call.ID,
			Content:    handlers.InterruptedToolResultContent,
			IsError:    true,
			CreatedAt:  now,
			UpdatedAt:  now,
		}); err != nil {
			logging.ErrorContext(ctx, "[Reconciler] Failed to write stranded spawn result",
				"toolCallID", call.ID, "childWorkflowID", call.ChildWorkflowID, "error", err)
			continue
		}

		// Status after the result: a call carrying a result but still marked
		// executing is the same stuck spinner in a different column, whereas a
		// terminal status with no result is the state that stranded it here.
		if err := db.UpsertToolCallStatus(ctx, r.repo, &db.ToolCall{
			ID:          call.ID,
			ChatID:      call.ChatID,
			ToolName:    call.ToolName,
			Status:      core.ToolCallStatusFailed,
			CompletedAt: &now,
		}); err != nil {
			logging.ErrorContext(ctx, "[Reconciler] Failed to close stranded spawn tool call",
				"toolCallID", call.ID, "error", err)
			continue
		}

		repaired++
		r.recordAnomaly(stats, anomalyStrandedSpawnRepaired)
	}

	if repaired > 0 {
		logging.ErrorContext(ctx, "[Reconciler] Repaired stranded spawn tool calls — a terminal child never reported back to its parent",
			"rows", repaired,
		)
	}
	return repaired, nil
}

// mailboxKindForTerminalWorkflowStatus maps a terminal workflows.status onto
// the mailbox's AgentMessageKind, mirroring the live path's
// spawnResultKindForMailbox (workflow.go) for the cases a REAL detached spawn
// goroutine can itself observe. Expired has no live-path equivalent — it is
// a reconciler-only outcome (a workflow the progress watchdog or stuck-task
// recovery gave up on) — so it maps to Failed, the closest honest label the
// mailbox vocabulary has; the message body says "expired" explicitly so the
// distinction is not lost.
func mailboxKindForTerminalWorkflowStatus(status core.WorkflowStatus) core.AgentMessageKind {
	switch status {
	case db.Cancelled():
		return core.AgentMessageKindCancelled
	case db.Completed():
		return core.AgentMessageKindCompletion
	default:
		// Failed, Expired, or any other terminal value this repair's own
		// query would not otherwise return.
		return core.AgentMessageKindFailed
	}
}

// repairStrandedBackgroundSpawns is repairStrandedSpawnToolCalls's async
// counterpart (spec: async-spawn-and-agent-messaging.md, §7.1): closes the
// gap where a background=true spawn's child workflow reached a terminal
// status but the detached goroutine that runs it
// (dispatchSpawnBackground/workflow.go) never got to enqueue — or failed to
// enqueue — the completion report into the parent's mailbox. Nothing else
// ever revisits these: the goroutine's own enqueue is fire-and-forget by
// design (a failed EnqueueAgentMessage activity call is logged, not
// retried past its own backoff), and the sync repair above cannot see a
// backgrounded call at all (see ListStrandedBackgroundSpawnToolCalls's
// comment for why).
//
// Idempotent and safe under concurrency: the insert goes through
// EnqueueAgentMessageIfAbsent, which is backed by
// idx_agent_messages_one_terminal_report_per_chat_spawn (a real DB constraint,
// not a check-then-insert in this code) — see the migration and query
// comments for the full reasoning. inserted=false here is the everyday
// "someone already reported this" outcome, not a failure, so it is neither
// logged as an error nor counted as an anomaly; only rows this pass itself
// newly closed count.
//
// Fail-closed by construction: ListStrandedBackgroundSpawnToolCalls's own
// WHERE clause excludes a child still running (2) or paused (6), so this
// function is never even offered one to fabricate a result for.
//
// The recipient's own liveness decides the row's status. Delivery happens
// ONLY in CallLLM, which drains the mailbox before it reads history,
// so a row addressed to a thread that has already exited is undeliverable
// the moment it is written — not late, unreachable. That is the COMMON case
// here rather than an edge: a background spawn runs as a workflow.Go
// goroutine inside the parent's own execution (dispatchSpawnBackground), so
// the parent dying is usually the very thing that stranded the child.
// Observed on chat 0dc5167e: two reports written by this repair, both still
// status=1 with delivered_at NULL, both permanently unreachable, addressed
// to a parent Temporal had terminated ninety seconds earlier.
//
// So when the parent is already terminal the report is written at status 3
// (undelivered) instead of 1 (queued) — the same vocabulary
// MarkQueuedAgentMessagesUndeliveredForThread and
// resolveOrphanedAgentMessages already use for exactly this fact. The row
// is still WRITTEN, never skipped, by the same house rule that query states:
// the row is the only surviving record that a sub-agent produced something,
// and it is what lets a reader see "this finished but nobody was left to
// hear it" instead of nothing at all.
//
// This cannot double-handle with resolveOrphanedAgentMessages, which is
// about to start seeing these rows once thread-status cascade lands. That
// sweep only touches status = 1 (both in its list query and in its UPDATE),
// and a row written here at status 3 was never queued — so the two paths
// address disjoint rows regardless of which runs first, and re-running
// either moves nothing. The ordering is not relied upon.
func (r *Reconciler) repairStrandedBackgroundSpawns(ctx context.Context, stats *passStats) (int, error) {
	stranded, err := r.toolCalls.ListStrandedBackgroundSpawnToolCalls(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to list stranded background spawn tool calls", err)
		return 0, fmt.Errorf("failed to list stranded background spawn tool calls: %w", err)
	}
	if len(stranded) == 0 {
		return 0, nil
	}

	repaired := 0
	undeliverable := 0
	resumableByChat := map[string]bool{}
	for _, call := range stranded {
		ctx := r.scope(ctx, call.ChatID, call.ChildThreadID, "")
		// A spawn whose ROOT execution died but is still resumable is not
		// stranded — it is waiting to be relaunched. Both resume paths bring
		// it back: reset-and-replay re-runs its goroutine, and the coarse
		// fresh restart (the only path for a history-limit death) relaunches
		// it from its backgrounded tool_calls row. Closing it here would
		// write a "lost in transit" report that permanently occupies the
		// spawn's one terminal-report slot, so the relaunched spawn's real
		// result could never reach its parent.
		resumable, seen := resumableByChat[call.ChatID]
		if !seen {
			resumable = r.rootAwaitingResume(ctx, call.ChatID)
			resumableByChat[call.ChatID] = resumable
		}
		if resumable {
			continue
		}
		if !call.HasReport && r.stoppedSpawnStillReporting(ctx, call) {
			continue
		}
		if call.HasReport {
			// The parent was already told — by the detached goroutine's own
			// enqueue, or by an earlier pass — so there is nothing to write
			// into its mailbox. But the report and the tool call's status are
			// written by different code, and nothing on the report path moves
			// the row: before this, a spawn that finished and reported
			// NORMALLY stayed "backgrounded" forever, because the query
			// filtered reported calls out and this close was never reached.
			// Observed: toolu_013CJA3i on chat 8bb0a875, child stopped and
			// its kind=4 report delivered on 10-01, row still status 6 on
			// 10-04. Not a repair, so no anomaly is counted.
			r.closeStrandedBackgroundSpawnCall(ctx, call)
			continue
		}
		if call.ParentThreadID == nil || *call.ParentThreadID == "" {
			// tool_calls.thread_id is nilable in general (a call can be
			// recorded before its message is finalized), but a spawn old
			// enough to have a terminal child always has it in practice.
			// Nothing to deliver into without a recipient thread — skip
			// rather than guess, and let a later pass pick it up once the
			// thread_id lands.
			logging.WarnContext(ctx, "[Reconciler] Stranded background spawn has no parent thread id, skipping",
				"toolCallID", call.ToolCallID, "childThreadID", call.ChildThreadID)
			continue
		}

		kind := mailboxKindForTerminalWorkflowStatus(call.WorkflowStatus)
		recipientDead := r.recipientThreadIsTerminal(ctx, *call.ParentThreadID)
		body := strandedBackgroundSpawnBody(call, recipientDead)

		status := core.AgentMessageStatusQueued
		if recipientDead {
			status = core.AgentMessageStatusUndelivered
		}

		toolCallID := call.ToolCallID
		inserted, err := r.mailbox.EnqueueAgentMessageIfAbsent(ctx, &db.AgentMessage{
			ID:           uuid.New().String(),
			ChatID:       call.ChatID,
			FromThreadID: call.ChildThreadID,
			ToThreadID:   *call.ParentThreadID,
			Kind:         kind,
			Body:         body,
			ToolCallID:   &toolCallID,
			Status:       status,
			CreatedAt:    time.Now().UTC(),
			Synthesized:  true,
		})
		if errors.Is(err, core.ErrSpawnReportSlotTaken) {
			// Another spawn in this chat reported under the same
			// provider-chosen id, so this one's outcome has nowhere to go.
			// Said once, loudly, and the call is still closed: leaving it
			// backgrounded would only repeat this every pass.
			logging.ErrorContext(ctx, "[Reconciler] Stranded background spawn's report slot is held by another spawn; its outcome cannot be delivered",
				"chatID", call.ChatID, "toolCallID", call.ToolCallID, "childThreadID", call.ChildThreadID, "error", err)
			r.closeStrandedBackgroundSpawnCall(ctx, call)
			continue
		}
		if err != nil {
			logging.ErrorContext(ctx, "[Reconciler] Failed to enqueue stranded background spawn completion",
				"toolCallID", call.ToolCallID, "childThreadID", call.ChildThreadID, "error", err)
			continue
		}

		// The tool_calls row is closed whether or not THIS pass wrote the
		// mailbox row. A call left at status 6 (backgrounded) reads as
		// in-flight in the UI forever, and the spawn it describes is over
		// either way — a report written by a concurrent pass does not clear
		// the status, and skipping the close on inserted=false is how both
		// spawns on chat 0dc5167e stayed "backgrounded" indefinitely.
		// UpsertToolCallStatus is idempotent and refuses to walk a terminal
		// row backwards, so repeating it costs a no-op write.
		r.closeStrandedBackgroundSpawnCall(ctx, call)

		if !inserted {
			// A terminal report already exists for this call — either the
			// detached goroutine's own enqueue landed after all, or a
			// concurrent reconciler pass won the race. Correct, not stale.
			continue
		}

		if recipientDead {
			undeliverable++
			r.recordAnomaly(stats, anomalyStrandedBackgroundSpawnUndeliverable)
			continue
		}
		repaired++
		r.recordAnomaly(stats, anomalyStrandedBackgroundSpawnRepaired)
	}

	if repaired > 0 {
		logging.ErrorContext(ctx, "[Reconciler] Repaired stranded background spawn tool calls — a terminal child never reported back to its parent's mailbox",
			"rows", repaired,
		)
	}
	if undeliverable > 0 {
		// ERROR, not Info, for the same reason ThreadStatus.resolveMailbox
		// logs at ERROR: every row here is a sub-agent's finished work that
		// no agent will ever read, because the parent was already gone.
		logging.ErrorContext(ctx, "[Reconciler] Recorded stranded background spawn reports as UNDELIVERED — the parent thread had already exited",
			"rows", undeliverable,
		)
	}
	return repaired + undeliverable, nil
}

// rootAwaitingResume reports whether a chat's root run ended FAILED with its
// position checkpoint still recorded — the state the next user message
// resumes from, relaunching the run's background spawns (see
// repairStrandedBackgroundSpawns). Completed and cancelled runs delete their
// checkpoint, so a checkpoint on a failed root is exactly "resumable".
//
// Errs toward "not awaiting resume" when anything cannot be read, preserving
// the repair's pre-existing behaviour rather than hiding a stranded spawn.
func (r *Reconciler) rootAwaitingResume(ctx context.Context, chatID string) bool {
	chat, err := r.chats.GetChat(ctx, chatID)
	if err != nil || chat == nil {
		return false
	}
	rootID := chat.MainThreadID()
	if rootID == "" {
		return false
	}
	root, err := r.workflows.LoadWorkflow(ctx, rootID)
	if err != nil || root == nil || root.Status != db.Failed() {
		return false
	}
	checkpoint, err := r.repo.GetWorkflowCheckpoint(ctx, rootID)
	return err == nil && checkpoint != nil
}

// stoppedSpawnStillReporting reports whether a CANCELLED background spawn's
// report is still on its way from the execution that runs it.
//
// A stop (spawn_stop, or the user cancelling a spawn card) goes through
// SpawnStopper, which signals the chat's execution and then writes the
// spawn's workflow row cancelled at once (CancelStoppedSpawn), so a reload
// shows the stop. The spawn's goroutine sees the signal at its next turn
// boundary and only then enqueues its "cancelled" report: 1s to 22min later
// in prod, longer while the spawn is parked on a question. In that window the
// row looked exactly like a spawn whose report was lost, and this repair wrote
// a "lost in transit (worker interruption)" placeholder that the real report
// superseded moments later. Every repair in prod from 11-04 to 11-07 was this
// (reliant #2394): the stop at 22:24:56, the repair at 22:25:10, the
// goroutine's report at 22:25:10.4.
//
// A completed or failed child has no such window: its goroutine writes the
// report before the child's terminal status (spawnReportBeforeTerminalChangeID),
// so it is not checked here. A cancelled one is still owed its report while
// the chat's execution is open, because that execution is the only place the
// goroutine can live. Once Temporal reports it closed (or does not have it),
// the report can only come from here, and the repair proceeds.
//
// Fails toward waiting: a describe that errors leaves the spawn for the next
// pass rather than writing a report that may be a lie.
func (r *Reconciler) stoppedSpawnStillReporting(ctx context.Context, call *db.StrandedBackgroundSpawn) bool {
	if call.WorkflowStatus != db.Cancelled() || r.tempClient == nil {
		return false
	}
	executionID := call.ChatID
	if chat, err := r.chats.GetChat(ctx, call.ChatID); err == nil && chat != nil && chat.MainThreadID() != "" {
		executionID = chat.MainThreadID()
	}
	desc, err := rtemporal.DescribeExecution(ctx, r.tempClient, executionID, "")
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) || strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "NotFound") {
			return false
		}
		logging.WarnContext(ctx, "[Reconciler] Could not ask Temporal whether a stopped spawn's run is still open; leaving it for the next pass",
			"toolCallID", call.ToolCallID, "childThreadID", call.ChildThreadID, "workflowID", executionID, "error", err)
		return true
	}
	if desc.GetWorkflowExecutionInfo().GetStatus() != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		return false
	}
	logging.DebugContext(ctx, "[Reconciler] Leaving a stopped background spawn: its run is still open and reports the stop itself",
		"toolCallID", call.ToolCallID, "childThreadID", call.ChildThreadID, "workflowID", executionID)
	return true
}

// recipientThreadIsTerminal reports whether a mailbox recipient's loop has
// already exited, deciding whether a report written for it can ever be
// delivered.
//
// Errs toward "still live" when the thread cannot be read: an unreadable
// thread row (transient DB error, or a recipient whose row is genuinely
// missing) is not evidence the agent is dead, and labelling a live thread's
// report undelivered would hide a message that was about to arrive. That is
// the same fail-closed direction ListThreadsWithOrphanedAgentMessages takes,
// and it is the recoverable mistake: a queued row that turns out to be
// stranded is caught by resolveOrphanedAgentMessages on a later pass, where
// a wrongly-undelivered one is never revisited.
func (r *Reconciler) recipientThreadIsTerminal(ctx context.Context, threadID string) bool {
	thread, err := r.repo.GetThread(ctx, threadID)
	if err != nil || thread == nil {
		logging.WarnContext(ctx, "[Reconciler] Could not read stranded spawn's parent thread; treating it as live",
			"threadID", threadID, "error", err)
		return false
	}
	return core.ThreadStatusIsTerminal(thread.Status)
}

// closeStrandedBackgroundSpawnCall moves a stranded spawn's tool_calls row
// off status 6 (backgrounded), which is not a terminal status and which the
// UI renders as still in flight.
//
// Cancelled, not failed, mirroring terminalDrainDetachedSpawns
// (runtime/workflow.go) — the live path that handles the same shape when a
// run ends with detached spawns still registered. "Cancelled" is the honest
// label: the call will never produce a result of its own, because the
// goroutine that would have produced one is gone. It is deliberately NOT
// "failed", which claims the spawn ran and errored; the child may well have
// completed successfully, and its outcome travels in the mailbox report
// beside this write.
//
// Best-effort: the mailbox report is the load-bearing half of this repair,
// and a failed status write must not cost the caller its progress on the
// rest of the batch.
func (r *Reconciler) closeStrandedBackgroundSpawnCall(ctx context.Context, call *db.StrandedBackgroundSpawn) {
	now := time.Now().UTC()
	if err := db.UpsertToolCallStatus(ctx, r.repo, &db.ToolCall{
		ID:          call.ToolCallID,
		ChatID:      call.ChatID,
		ToolName:    "spawn",
		Status:      core.ToolCallStatusCancelled,
		CompletedAt: &now,
	}); err != nil {
		logging.ErrorContext(ctx, "[Reconciler] Failed to close stranded background spawn tool call",
			"toolCallID", call.ToolCallID, "error", err)
	}
}

// strandedBackgroundSpawnBody writes the report the parent (or, when the
// parent is gone, whoever reads the row later) sees.
//
// The undeliverable variant does not tell a dead agent to go run
// spawn_status: nothing will read it, and the instruction would be addressed
// to no one. It states what happened instead, so the row is legible as a
// record rather than as a pending instruction.
//
// This used to branch on an EXPIRED workflow status to say "the run expired"
// rather than "the result was lost". That branch was unreachable — nothing
// ever wrote EXPIRED — so every caller has always taken the wording below,
// and only the reachable variants remain.
func strandedBackgroundSpawnBody(call *db.StrandedBackgroundSpawn, recipientDead bool) string {
	if recipientDead {
		return fmt.Sprintf(
			"Sub-agent %q finished, but the thread that spawned it had already exited — "+
				"this report was never delivered.",
			call.ChildThreadID,
		)
	}
	return fmt.Sprintf(
		"Sub-agent finished while its result was lost in transit (worker interruption). "+
			"Use spawn_status(agent_id=%q) to see what it produced.",
		call.ChildThreadID,
	)
}

// resolveOrphanedAgentMessages marks mailbox rows undelivered when the thread
// they were queued for has already exited, and returns how many rows it moved.
//
// A message is delivered only by CallLLM, which drains the thread's mailbox
// before it reads history. A human (SendAgentMessage) or peer agent
// (spawn_send) can queue into a thread that is genuinely running and whose
// loop then exits before another CallLLM. Observed on real data: two human
// messages queued at 00:06:31 and 00:06:51 into a thread that completed at
// 00:06:56, still queued with delivered_at NULL, with the user told both
// would be read at the agent's next turn.
//
// For the chat's ROOT thread that race is now closed where it happens, not
// here. Every enqueue rings the thread-wake doorbell; the run gives a wake
// that landed after its last turn a turn of its own (the loop-exit gate) or
// continues as a fresh run for it (late_wake.go); and a doorbell that reaches
// no run makes the sender re-send the text as a message, which starts one.
// Those runs do the delivering. What is left for this sweep is the
// genuinely unreachable: a sub-agent that finished with mail in its box (the
// live path, ThreadStatusActivity.resolveMailbox, resolves those as the
// thread goes terminal; this catches what it missed), rows older than that
// path, and runs that died without their bookkeeping.
//
// Which is why it must not touch a thread whose run is still open. A root
// run that delivers a late row has stamped the thread terminal ("completed")
// first, and keeps it so until its successor starts and revives it; the row
// is in flight across exactly that gap, under the same workflow ID. So a
// thread whose owning workflow Temporal reports RUNNING is skipped, and so is
// one Temporal cannot answer for — see mailboxMayStillBeDelivered.
//
// Deliberately mirrors repairStrandedSpawnToolCalls and
// repairStrandedBackgroundSpawns: same backstop role, same durable evidence,
// same fail-closed direction. ListThreadsWithOrphanedAgentMessages never
// returns a thread that is still live, and the UPDATE itself matches only
// status = 1, so a message the drain is about to deliver cannot be
// relabelled undelivered by a pass that raced it. Marking a live thread's
// queue would destroy a message that was about to arrive — strictly worse
// and unrecoverable, where a missed orphan is simply caught next pass.
//
// The answer can go stale before the UPDATE: a wait's result is queued on a
// thread whose run has closed, and a run is started to read it. Both happen
// under the chat's run-control lock (ChatService.DeliverWaitResult), so the
// sweep asks again under that lock before it marks anything. The first,
// unlocked question only keeps it from locking the chats of live runs. No
// lock, no marking: the thread is left for the next pass.
//
// Rows are marked, never deleted: the row is the only surviving record that
// the user said something, and it is what lets the UI report "never
// delivered" honestly instead of showing a promise it cannot keep.
func (r *Reconciler) resolveOrphanedAgentMessages(ctx context.Context, stats *passStats) (int, error) {
	threadIDs, err := r.orphans.ListThreadsWithOrphanedAgentMessages(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to list threads with orphaned agent messages", err)
		return 0, fmt.Errorf("failed to list threads with orphaned agent messages: %w", err)
	}
	if len(threadIDs) == 0 || r.runLocks == nil {
		return 0, nil
	}

	resolved := 0
	for _, threadID := range threadIDs {
		ctx := r.scope(ctx, "", threadID, "")
		if r.mailboxMayStillBeDelivered(ctx, threadID) {
			continue
		}
		rows, err := r.markOrphanedMailbox(ctx, threadID)
		if err != nil {
			logging.ErrorContext(ctx, "[Reconciler] Failed to resolve orphaned agent messages",
				"threadID", threadID, "error", err)
			continue
		}
		if rows == 0 {
			// The live path (or a concurrent pass) got there first between
			// the list and this update. Correct, not stale.
			continue
		}
		resolved += int(rows)
		for i := int64(0); i < rows; i++ {
			r.recordAnomaly(stats, anomalyOrphanedAgentMessagesResolved)
		}
	}

	if resolved > 0 {
		logging.ErrorContext(ctx, "[Reconciler] Resolved orphaned agent messages — queued for a thread whose loop had already exited",
			"rows", resolved,
			"threads", len(threadIDs),
		)
	}
	return resolved, nil
}

// markOrphanedMailbox marks the thread's queued rows undelivered, under its
// chat's run-control lock, unless a run that may read them has started since
// the caller looked. It returns how many rows it marked.
func (r *Reconciler) markOrphanedMailbox(ctx context.Context, threadID string) (int64, error) {
	thread, err := r.repo.GetThread(ctx, threadID)
	if err != nil {
		return 0, fmt.Errorf("load thread: %w", err)
	}
	if thread == nil {
		return 0, nil
	}
	release, err := r.runLocks.LockChatRunControl(ctx, thread.ChatID)
	if err != nil {
		return 0, fmt.Errorf("lock chat %s's run control: %w", thread.ChatID, err)
	}
	defer release()
	if r.mailboxMayStillBeDelivered(ctx, threadID) {
		return 0, nil
	}
	return r.orphans.MarkQueuedAgentMessagesUndeliveredForThread(ctx, threadID)
}

// mailboxMayStillBeDelivered reports whether a terminal thread's queued rows
// could yet be drained, because the workflow that owns the thread is still
// open in Temporal: finishing, or continued as a fresh run that has not yet
// revived the thread. Fails closed — a workflow Temporal cannot answer for is
// treated as open, and the thread is revisited next pass. Only a workflow
// Temporal does not have, or reports closed, is final.
func (r *Reconciler) mailboxMayStillBeDelivered(ctx context.Context, threadID string) bool {
	if r.tempClient == nil {
		return false
	}
	ownerID := threadID
	thread, err := r.repo.GetThread(ctx, threadID)
	if err == nil && thread != nil && thread.WorkflowID != nil && *thread.WorkflowID != "" {
		ownerID = *thread.WorkflowID
	}
	// A sub-agent that stopped on an error has not exited for good: a
	// message to it resumes it, and the resumed run's first turn drains
	// these rows — whether its chat's run is open or not, since a message to
	// a stopped agent of a chat with no run starts one. Its own workflow row
	// is no Temporal execution to ask (a spawn runs inside its chat's), so
	// the check below would call every such row orphaned.
	if err == nil && thread != nil && r.stoppedSubAgentResumable(ctx, thread) {
		logging.DebugContext(ctx, "[Reconciler] Leaving a stopped sub-agent's queued mail: a message resumes it, and its resumed run reads them",
			"threadID", threadID, "chatID", thread.ChatID)
		return true
	}
	// A chat holding a message queued for its machine is owed a run, and
	// that run drains this mailbox (queueddelivery). Its rows are not
	// orphaned, however long the machine takes.
	if err == nil && thread != nil && r.chatHoldsQueuedMessage(ctx, thread.ChatID) {
		logging.DebugContext(ctx, "[Reconciler] Leaving a terminal thread's queued mail: its chat holds a message queued for its machine",
			"threadID", threadID, "chatID", thread.ChatID)
		return true
	}
	desc, err := rtemporal.DescribeExecution(ctx, r.tempClient, ownerID, "")
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) || strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "NotFound") {
			return false
		}
		logging.WarnContext(ctx, "[Reconciler] Could not ask Temporal whether a thread's run is still open; leaving its mailbox for the next pass",
			"threadID", threadID, "workflowID", ownerID, "error", err)
		return true
	}
	if desc.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		logging.InfoContext(ctx, "[Reconciler] Leaving a terminal thread's queued mail: its run is still open and may deliver it",
			"threadID", threadID, "workflowID", ownerID)
		return true
	}
	return false
}

// stoppedSubAgentResumable reports whether thread is a sub-agent that stopped
// on an error and can still be resumed: a spawn thread whose run failed, under
// a parent that has not finished for good. A parent that completed or was
// cancelled has nothing to report a resumed run to; the chat's main thread,
// and a parent that is itself stopped on an error, still do. Errs toward
// resumable when the parent cannot be read — the sweep's fail-closed side.
func (r *Reconciler) stoppedSubAgentResumable(ctx context.Context, thread *db.Thread) bool {
	if thread.Origin != db.ThreadOriginSpawn || thread.Status != db.ThreadStatusFailed {
		return false
	}
	if thread.ParentThreadID == nil || *thread.ParentThreadID == "" {
		return true
	}
	parent, err := r.repo.GetThread(ctx, *thread.ParentThreadID)
	if err != nil || parent == nil || parent.Origin != db.ThreadOriginSpawn {
		return true
	}
	return parent.Status != db.ThreadStatusCompleted && parent.Status != db.ThreadStatusCancelled
}

// ReconcileRunningWorkflows reconciles all workflows with status running OR
// paused. This is the main entry point for background reconciliation.
//
// Paused workflows MUST be in the pass: reconcileWorkflow's paused-specific
// repairs (paused row whose Temporal execution ended → repair to terminal;
// paused execution whose replay is wedged → terminate + mark failed) are
// unreachable otherwise — a paused zombie then burns workflow-task retries
// forever with no path back to a usable chat.
// Returns the number of workflows reconciled and any errors encountered.
func (r *Reconciler) ReconcileRunningWorkflows(ctx context.Context) (reconciled int, errors []error) {
	// One passStats per pass: anomalies are aggregated into a single summary
	// line, emitted on every exit path (the reap below repairs rows even on a
	// pass where nothing is left running).
	stats := &passStats{}
	defer func() {
		// One summary line per pass when anything anomalous was found; silence
		// when clean. The per-anomaly detail is in the ERROR logs.
		if total, summary := stats.snapshot(); total > 0 {
			logging.InfoContext(ctx, "[Reconciler] Anomalies this pass",
				"total", total,
				"byClass", summary,
			)
		}
	}()

	reaped, reapErr := r.reapOrphanedDescendants(ctx, stats)
	reconciled += reaped
	if reapErr != nil {
		errors = append(errors, reapErr)
	}

	// Threads next: reapOrphanedDescendants can itself be what just made a
	// workflow terminal, which is precisely the condition reapOrphanedThreads
	// looks for, so running this second catches rows the reap above just
	// orphaned instead of leaving them stranded until the next pass.
	reapedThreads, reapThreadsErr := r.reapOrphanedThreads(ctx, stats)
	reconciled += reapedThreads
	if reapThreadsErr != nil {
		errors = append(errors, reapThreadsErr)
	}

	// After the reaps: reaping moves a child to a terminal status, which is
	// precisely the condition that strands its parent's spawn call, so running
	// this second lets both repairs land in the same pass instead of leaving
	// the parent blocked until the next one.
	if _, repairErr := r.repairStrandedSpawnToolCalls(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Same reasoning, async spawn's counterpart (spec §7.1): a reap above can
	// just as easily strand a backgrounded spawn's mailbox report as it can
	// strand a synchronous spawn's tool result.
	if _, repairErr := r.repairStrandedBackgroundSpawns(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Before the mailbox sweep, which would mark a row an answer's send had
	// queued for a run it has yet to start.
	if repairErr := r.sweepOwedAnswers(ctx); repairErr != nil {
		errors = append(errors, repairErr)
	}
	if repairErr := r.sweepOwedDecisions(ctx); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Before the mailbox sweep: a message queued for a machine that is back
	// gets its run (and its thread revived) here, so the sweep below finds
	// the thread live rather than orphaned.
	if repairErr := r.sweepQueuedDeliveries(ctx); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Last of the three, for the same reason the two above run after the
	// reap: a cascade that moves a thread to a terminal status is exactly
	// what strands its mailbox, so resolving here catches the rows this very
	// pass orphaned rather than leaving them until the next one.
	if _, repairErr := r.resolveOrphanedAgentMessages(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// After the reaps too: a run they just ended leaves its approvals with
	// nothing waiting on them.
	if _, repairErr := r.resolveStaleApprovals(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	if repairErr := r.announceApprovalResolutions(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Backgrounded processes are independent of every workflow repair above:
	// their owner is a daemon, not a workflow, so a process outlives the turn
	// (and the run) that started it, and only its daemon can say it ended.
	if _, repairErr := r.reconcileBackgroundedProcesses(ctx, stats); repairErr != nil {
		errors = append(errors, repairErr)
	}
	// Before the active list: a stranded start whose run Temporal does have
	// moves to ACTIVE here, so the drift scan below already compares it with
	// that run in this pass.
	settled, strandedErr := r.markStrandedStarts(ctx, stats)
	reconciled += settled
	if strandedErr != nil {
		errors = append(errors, strandedErr)
	}

	allWorkflows, err := r.repo.ListWorkflowsByStatus(ctx, db.Active())
	if err != nil {
		return reconciled, append(errors, fmt.Errorf("failed to list running workflows: %w", err))
	}
	pausedWorkflows, err := r.repo.ListWorkflowsByStatus(ctx, db.Paused())
	if err != nil {
		return reconciled, append(errors, fmt.Errorf("failed to list paused workflows: %w", err))
	}
	allWorkflows = append(allWorkflows, pausedWorkflows...)

	if len(allWorkflows) == 0 {
		// Nothing running: any leftover debounce/streak entries are moot.
		r.pruneStuckObservations(nil)
		r.pruneProgressObservations(nil)
		r.pruneStallObservations(nil)
		r.resetGuard.Prune(nil)
		return reconciled, errors
	}

	logging.DebugContext(ctx, "[Reconciler] Reconciling workflows",
		"running", len(allWorkflows),
	)

	// Reconcile each workflow in parallel (with limited concurrency).
	// One pollerState per pass: the poller check is fetched lazily on the
	// first stuck observation and cached for every other workflow this pass.
	pollers := &pollerState{}
	const maxConcurrency = 10
	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, wf := range allWorkflows {
		wg.Add(1)
		go func(wf *db.Workflow) {
			defer wg.Done()
			sem <- struct{}{}        // Acquire semaphore
			defer func() { <-sem }() // Release semaphore

			result := r.reconcileWorkflow(ctx, wf, pollers, stats)
			if result.WasStale {
				mu.Lock()
				reconciled++
				mu.Unlock()
			}
			if result.Error != nil {
				mu.Lock()
				errors = append(errors, result.Error)
				mu.Unlock()
			}
		}(wf)
	}

	wg.Wait()

	// Drop debounce/streak entries for workflows no longer in the pass
	// (running or paused).
	runningIDs := make(map[string]bool, len(allWorkflows))
	for _, wf := range allWorkflows {
		runningIDs[wf.ID] = true
	}
	r.pruneStuckObservations(runningIDs)
	r.pruneProgressObservations(runningIDs)
	r.pruneStallObservations(runningIDs)
	r.resetGuard.Prune(runningIDs)

	if reconciled > 0 {
		logging.InfoContext(ctx, "[Reconciler] Reconciliation complete",
			"reconciled", reconciled,
			"errors", len(errors),
		)
	}

	return reconciled, errors
}

// addWorkflowErrorMessage adds an error message to the chat explaining the workflow failure
func (r *Reconciler) addWorkflowErrorMessage(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState) error {
	var stuckInfo string
	if state.StuckTaskType == "workflow" {
		stuckInfo = "A workflow task"
	} else {
		stuckInfo = fmt.Sprintf("Activity '%s'", state.StuckActivityType)
	}

	errorText := fmt.Sprintf(
		"⚠️ **Workflow Error**\n\n"+
			"%s became stuck and automatic recovery was attempted but failed. "+
			"The workflow has been terminated.\n\n"+
			"**To continue:** Send a new message to restart the conversation.",
		stuckInfo,
	)

	// Use SaveMessageToThread which handles creating message + content block atomically
	_, err := r.messages.SaveMessageToThread(ctx, wf.ChatID, wf.Thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), errorText, &wf.ID, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to create error message: %w", err)
	}

	return nil
}

// emitSilentTerminationError tells the user their run died, when the run
// itself could not.
//
// Every other terminal path in the system reports itself: the workflow's
// completion handler runs, calls the WorkflowError activity, and a chat_updates
// row reaches the UI. A hard Temporal TERMINATE has no such path. The worker
// receives no further workflow task, so NO workflow code executes again —
// not the completion handler, not the status activity, not the error
// activity. Measured on the incident this was written for: the WorkflowError
// activity fired exactly once across a 51,199-event history that ended in
// termination, and the user watched agents that were already dead appear to
// keep running (dev-docs/incidents/2026-08-12-spawn-history-cap.md).
//
// The reconciler is the only component that ever observes the death, so it is
// the only place the error can come from. It shares the activity's writer
// (handlers.WriteWorkflowError) rather than reproducing the payload, so the
// shape the frontend reads cannot drift between the two emitters.
//
// Scoped to wf.Thread, never to the chat: a chat-scoped error has nothing for
// the timeline to filter on and renders inside every thread of the chat,
// including spawns that started long after the incident (see the comment on
// WorkflowErrorInput.Thread).
//
// Idempotency comes from the caller, not from here: this runs only on the
// pass whose CompareAndSwapWorkflowStatus actually won the transition out of
// running/paused. Every later pass reads a DB status that already matches
// Temporal, finds no mismatch, and never reaches this function — so the ~30s
// reconcile loop cannot repeat the error.
//
// continued says the reconciler already started a run that is answering the
// user's message (continueAfterEnd), so the summary does not ask them to send
// it again.
func (r *Reconciler) emitSilentTerminationError(ctx context.Context, wf *db.Workflow, end silentEnd, continued bool) {
	held := chathold.Held(chathold.Check(ctx, r.workflows, wf.ChatID))
	summary := end.userSummary(continued, held)
	message := summary
	if end.closeStatus == enums.WORKFLOW_EXECUTION_STATUS_FAILED && end.reason != "" {
		// Only a run that failed on its own carries a cause worth showing:
		// the root of its error chain, written by the code that failed
		// ("this workflow requires a daemon but none is available").
		// Terminated and timed-out closes carry an operator's or the
		// server's note instead, which is for the log (logSilentEnd).
		message = fmt.Sprintf("%s Cause: %s", summary, end.reason)
	}

	if _, err := handlers.WriteWorkflowError(ctx, r.repo, handlers.WorkflowErrorInput{
		ChatID:       wf.ChatID,
		WorkflowID:   wf.ID,
		WorkflowName: wf.WorkflowName,
		ErrorType:    silentTerminationErrorType,
		ErrorMessage: message,
		ErrorSummary: summary,
		Thread:       wf.Thread,
	}); err != nil {
		logging.WarnContext(ctx, "[Reconciler] Failed to emit termination error to chat",
			"error", err,
			"workflowID", wf.ID,
			"chatID", wf.ChatID,
		)
	}
}

// silentEnd is how a run that ended without reporting it ended, as Temporal
// recorded it.
type silentEnd struct {
	closeStatus enums.WorkflowExecutionStatus
	// reason is Temporal's own words for why the run closed, "" when it has
	// none (see closeReason).
	reason string
	// userError says the failure that closed a FAILED run is one only the
	// user can act on (#686): its root cause is an ApplicationError marked
	// benign at the activity boundary — their machine is offline, their
	// provider is out of credit.
	userError bool
}

// err is the close as an error for a log record, classified as #686's
// error-class handler reads it: benign when it is the user's to act on.
func (e silentEnd) err() error {
	reason := e.reason
	if reason == "" {
		reason = "Temporal recorded no reason"
	}
	if e.userError {
		return temporal.NewApplicationErrorWithOptions(reason, "", temporal.ApplicationErrorOptions{Category: temporal.ApplicationErrorCategoryBenign})
	}
	return errors.New(reason)
}

// userSummary is the chat copy for this end: plain language, what happened
// and what happens next, never Temporal's reason.
func (e silentEnd) userSummary(continued, held bool) string {
	timedOut := e.closeStatus == enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT
	switch {
	case timedOut && continued:
		return silentTimeoutContinuedSummary
	case timedOut && held:
		return silentTimeoutHeldSummary
	case timedOut:
		return silentTimeoutSummary
	case continued:
		return silentTerminationContinuedSummary
	case held:
		return silentTerminationHeldSummary
	default:
		return silentTerminationSummary
	}
}

// silentEnd reads how a run that never reported its end actually ended. Only
// called on the pass that won the status swap, so it reads the close event
// once per dead run.
func (r *Reconciler) silentEnd(ctx context.Context, workflowID string, state *TemporalWorkflowState) silentEnd {
	end := silentEnd{closeStatus: state.CloseStatus}
	end.reason, end.userError = r.closeReason(ctx, workflowID, state)
	return end
}

// logSilentEnd reports a run that ended without saying so, at the level its
// end calls for — #689's rule for the thread reap:
//   - Terminated or timed out: Temporal stopped the run without executing any
//     more of its code (an operator, the history cap, a timeout), so nothing
//     COULD report it. Repairing the row and telling the user is the designed
//     recovery: INFO, silent_terminal_drift_expected.
//   - Anything else: the run's own code ran to an end — or Temporal cannot say
//     how it ended — and still did not report it: ERROR,
//     silent_terminal_drift. Unless the failure that ended it is the user's
//     to act on, which the error-class handler (#686) writes at INFO with
//     error_class=user so it never becomes an issue; it is counted as expected.
func (r *Reconciler) logSilentEnd(stats *passStats, message string, wf *db.Workflow, end silentEnd) {
	fields := []any{
		"workflowID", wf.ID,
		"chatID", wf.ChatID,
		"thread", wf.Thread,
		"closeStatus", closeStatusLabel(end.closeStatus),
	}
	if ranNoWorkflowCode(end.closeStatus) {
		r.recordAnomaly(stats, anomalySilentTerminalDriftExpected)
		logging.Info(message, append(fields, "reason", end.reason)...)
		return
	}
	if end.userError {
		r.recordAnomaly(stats, anomalySilentTerminalDriftExpected)
	} else {
		r.recordAnomaly(stats, anomalySilentTerminalDrift)
	}
	logging.Error(message, append(fields, "error", end.err())...)
}

// closeReason returns what Temporal recorded about WHY the run closed, or ""
// when there is nothing to be had: the operator/system reason on a
// WorkflowExecutionTerminated event, or the root cause of the error chain on a
// WorkflowExecutionFailed event — and, for the latter, whether that root
// cause is the user's to act on.
//
// The FAILED half exists because a failure can reach the silent path too. A
// reset-and-replay resume that lands after a recorded activity failure
// replays that failure and closes the new run in milliseconds; the
// WorkflowError activity that reported it the first time is already in
// history, so it never fires again and the user would otherwise get the bare
// "stopped by the system". The close event still carries the whole chain, and
// its innermost message is the actionable one ("this workflow requires a
// daemon but none is available…") rather than the SDK's outer wrapper text
// ("activity error (type: …, scheduledEventID: …)").
//
// Only called on the single pass that won the status swap — so this costs one
// extra Temporal call per dead workflow, once, not once per pass. The
// close-event filter keeps it to the last event rather than paging a history
// that, for the motivating incident, was 51,199 events long.
func (r *Reconciler) closeReason(ctx context.Context, workflowID string, state *TemporalWorkflowState) (reason string, userError bool) {
	iter := r.tempClient.GetWorkflowHistory(ctx, workflowID, state.RunID, false, enums.HISTORY_EVENT_FILTER_TYPE_CLOSE_EVENT)
	for iter.HasNext() {
		event, err := iter.Next()
		if err != nil {
			// Best-effort enrichment: the error is still emitted without it.
			logging.WarnContext(ctx, "[Reconciler] Failed to read close event for close reason",
				"error", err,
				"workflowID", workflowID,
			)
			return "", false
		}
		if attrs := event.GetWorkflowExecutionTerminatedEventAttributes(); attrs != nil {
			return attrs.GetReason(), false
		}
		if attrs := event.GetWorkflowExecutionFailedEventAttributes(); attrs != nil {
			return rootCauseMessage(attrs.GetFailure()), rootCauseIsBenign(attrs.GetFailure())
		}
	}
	return "", false
}

// rootCauseMessage returns the innermost non-empty message of a failure
// chain, or "" for a nil chain.
func rootCauseMessage(f *failurepb.Failure) string {
	msg := ""
	for ; f != nil; f = f.GetCause() {
		if m := f.GetMessage(); m != "" {
			msg = m
		}
	}
	return msg
}

// rootCauseIsBenign reports whether the innermost application failure of a
// chain was marked benign — a user error, as the activity boundary records
// one (temporalclass.Category). The workflow's own wrapping of it is never
// marked, so the outer failures say nothing.
func rootCauseIsBenign(f *failurepb.Failure) bool {
	benign := false
	for ; f != nil; f = f.GetCause() {
		if info := f.GetApplicationFailureInfo(); info != nil {
			benign = info.GetCategory() == enums.APPLICATION_ERROR_CATEGORY_BENIGN
		}
	}
	return benign
}

// passTimeout bounds one background pass.
const passTimeout = 30 * time.Second

// stopWait bounds how long Stop waits for the pass it cancelled to return. It
// was 5s while the pass ignored the cancel and ran on to passTimeout, so the
// process closed its database under a live pass. Kept well inside the
// server's SHUTDOWN_TIMEOUT (30s), which every component's Close shares.
const stopWait = 10 * time.Second

// StartBackgroundReconciliation starts the background reconciliation loop.
// It periodically checks all running workflows and reconciles any stale state.
// Call Stop() to stop the background loop.
func (r *Reconciler) StartBackgroundReconciliation(ctx context.Context) {
	r.mu.Lock()
	if r.isRunning {
		r.mu.Unlock()
		return
	}
	r.isRunning = true
	r.stopPolling = make(chan struct{})
	r.pollDone = make(chan struct{})
	r.mu.Unlock()

	logging.InfoContext(ctx, "[Reconciler] Starting background reconciliation",
		"interval", r.pollInterval,
	)

	// A pass in flight ends when the loop does — ctx done or Stop — rather
	// than running on to its own timeout: the process shuts down right after,
	// and a pass that outlived Stop's wait ran its queries on a closed pool
	// ("sql: database is closed", prod 758bde53, one ERROR per deploy).
	loopCtx, cancelLoop := context.WithCancel(ctx)
	stopPolling := r.stopPolling
	go func() {
		select {
		case <-stopPolling:
			cancelLoop()
		case <-loopCtx.Done():
		}
	}()

	go func() {
		defer close(r.pollDone)
		defer cancelLoop()

		ticker := time.NewTicker(r.pollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				logging.InfoContext(ctx, "[Reconciler] Context cancelled, stopping background reconciliation")
				return
			case <-r.stopPolling:
				logging.InfoContext(ctx, "[Reconciler] Stop signal received, stopping background reconciliation")
				return
			case <-ticker.C:
				// Run reconciliation with a timeout, as one trace: without a
				// root span every query and Temporal call of the pass is an
				// orphan root of its own.
				var reconciled int
				var errors []error
				_ = observe.RunRoot(context.WithoutCancel(ctx), "worker.reconcile.running_workflows", func(ctx context.Context) error {
					reconcileCtx, cancel := context.WithTimeout(ctx, passTimeout)
					defer cancel()
					stopCancel := context.AfterFunc(loopCtx, cancel)
					defer stopCancel()
					reconciled, errors = r.ReconcileRunningWorkflows(reconcileCtx)
					return nil
				})

				if len(errors) > 0 && loopCtx.Err() == nil {
					logging.WarnContext(ctx, "[Reconciler] Background reconciliation had errors",
						"reconciled", reconciled,
						"errors", len(errors),
					)
				}
			}
		}
	}()
}

// Stop stops the background reconciliation loop.
func (r *Reconciler) Stop() {
	r.mu.Lock()
	if !r.isRunning {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()

	logging.Info("[Reconciler] Stopping background reconciliation")

	// Signal stop
	close(r.stopPolling)

	// Wait for the pass in flight to end. Stop cancelled it, so this is as
	// long as its current query or Temporal call takes to return; stopWait
	// only bounds a call that ignores its context.
	select {
	case <-r.pollDone:
		logging.Info("[Reconciler] Background reconciliation stopped")
	case <-time.After(stopWait):
		logging.Warn("[Reconciler] Timeout waiting for background reconciliation to stop")
	}

	r.mu.Lock()
	r.isRunning = false
	r.mu.Unlock()
}
