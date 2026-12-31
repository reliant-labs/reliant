// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/ptr"

	"github.com/reliant-labs/reliant/internal/chatmarkers"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/errclass"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/workflow/lifecycle"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// NOTE: Type conversion code has been removed!
// Temporal's serialization layer handles all JSON marshaling/unmarshaling.
// Activities receive typed inputs directly - no manual map-to-struct conversion needed.
// This simplification eliminates ~400 lines of reflection-based conversion code.

// ============================================================================
// TYPED ACTIVITY INTERFACE (with generics for type safety)
// ============================================================================

// TypedActivity is a generic activity interface with strongly-typed inputs/outputs
// Similar to our tool registry pattern
type TypedActivity[TInput any, TOutput any] interface {
	// Name returns the activity name for registration
	Name() string

	// Execute runs the activity with typed inputs and returns typed output
	Execute(ctx context.Context, input TInput) (TOutput, error)
}

// ============================================================================
// ERROR CLASSIFICATION (copied from activities package to avoid import cycle)
// ============================================================================

// TerminalError indicates an error that should not be retried
type TerminalError struct {
	Message string
	Cause   error
}

func (e *TerminalError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Cause)
	}
	return e.Message
}

func (e *TerminalError) Unwrap() error {
	return e.Cause
}

// markTextOnlyUserError marks as user errors (svcerr.ClassUser) the activity
// failures classifyError recognises only by their text: provider credit or
// quota exhaustion, a provider usage window, spent Reliant credit, and a
// prompt the provider refused under its usage policy. Each is
// the user's to fix, and the same rule that makes classifyError stop retrying
// them makes them user errors — written at INFO, never sent to Sentry.
//
// Typed user errors (RetryAfterTooLongError, ProviderUnavailableError,
// ErrDaemonPending, ...) already carry their class; this covers the ones a
// driver hands back as provider text. The error's text and identity are
// unchanged.
func markTextOnlyUserError(err error) error {
	if err == nil || !errclass.IsServerError(err) {
		return err
	}
	if drivererrors.IsProviderCreditExhaustion(err) {
		return svcerr.WithClass(err, svcerr.ClassUser)
	}
	// A conversation that outgrew the model's window even after call_llm
	// trimmed the request: the user's to change (a new chat, a larger model).
	if errors.Is(err, drivererrors.ErrContextOverflow) {
		return svcerr.WithClass(err, svcerr.ClassUser)
	}
	// The provider refused the user's prompt under its usage policy (prod
	// c1ef7abd): the content is the user's to change.
	if drivererrors.IsProviderPromptRefusal(err) {
		return svcerr.WithClass(err, svcerr.ClassUser)
	}
	if kind, _, ok := chatmarkers.Extract(err.Error()); ok &&
		(kind == chatmarkers.KindProviderUsageLimit || kind == chatmarkers.KindReliantManagedQuotaExhausted ||
			kind == chatmarkers.KindOrgPolicyRefused) {
		return svcerr.WithClass(err, svcerr.ClassUser)
	}
	return err
}

// ContextOverflowErrType is the Temporal error type of an activity failure
// caused by drivererrors.ErrContextOverflow: a request the provider refused as
// larger than the model's context window even after call_llm shrank it.
// Never retryable.
const ContextOverflowErrType = "LLMContextOverflow"

// StreamEndedEarlyErrType is the Temporal error type of an activity failure
// caused by drivererrors.ErrStreamEndedEarly. Always retryable.
const StreamEndedEarlyErrType = "LLMStreamEndedEarly"

// classifyError determines if an error is terminal or transient
// Returns a Temporal-compatible error that controls retry behavior
func classifyError(err error) error {
	if err == nil {
		return nil
	}

	var app *temporal.ApplicationError
	if errors.As(err, &app) && app.Type() == "ProviderSwitchHold" {
		return err
	}
	// The run step classifies its own failures, and the workflow branches on
	// the type (endsRunInsteadOfPausing). Their messages carry a machine's
	// status and a transport's text verbatim, so the text rules below could
	// match ("not found", "permission denied") and replace the type with
	// TerminalError — and a machine-unavailable run would pause, holding its
	// automation's slot, instead of ending. A retryable one (RunStepReleased)
	// keeps its retry the same way.
	if errors.As(err, &app) && strings.HasPrefix(app.Type(), "RunStep") {
		return err
	}
	// Its message names the provider and the caps that do work, never text a
	// rule below may read.
	if errors.As(err, &app) && app.Type() == activitytypes.BudgetUnmeasurableErrType {
		return app
	}
	// Check if already classified as TerminalError
	var terminalErr *TerminalError
	if errors.As(err, &terminalErr) {
		return temporal.NewNonRetryableApplicationError(terminalErr.Error(), "TerminalError", terminalErr.Cause)
	}

	// An error that knows its own retry schedule (a stalled LLM stream) gets
	// it, rather than the step's blanket policy.
	var scheduled selfSchedulingRetry
	if errors.As(err, &scheduled) {
		delay, retry := scheduled.RetryAfter()
		return temporal.NewApplicationErrorWithOptions(err.Error(), scheduled.TemporalErrorType(),
			temporal.ApplicationErrorOptions{NonRetryable: !retry, NextRetryDelay: delay, Cause: err})
	}

	// A provider stream that closed before its terminal event is a response
	// cut short in transit: always retryable, and decided by identity before
	// every text rule below, so no word a layer above wraps it in ("not
	// found", "invalid") can make it terminal. This runs in the worker, where
	// the Go error still carries its identity; it crosses to the workflow as
	// a typed, retryable ApplicationError (flattenForTemporal keeps the type
	// and NonRetryable=false).
	if errors.Is(err, drivererrors.ErrStreamEndedEarly) {
		return temporal.NewApplicationErrorWithOptions(err.Error(), StreamEndedEarlyErrType,
			temporal.ApplicationErrorOptions{NonRetryable: false, Cause: err})
	}

	// A database that did not answer is always retryable, and is decided
	// before every text rule below: its message carries whatever the layers
	// above wrapped the driver error in, and on 2026-11-02 one of them called
	// PgBouncer's server_login_retry "thread … does not exist", which the
	// "does not exist" rule made terminal (reliant#2100). An attempt the
	// wrapper already held for the database arrives typed.
	if errors.As(err, &app) && app.Type() == DatabaseUnavailableErrType {
		return err
	}
	if dbconn.Unavailable(err) {
		return temporal.NewApplicationErrorWithOptions("database unavailable", DatabaseUnavailableErrType,
			temporal.ApplicationErrorOptions{Cause: err})
	}

	var retried retriedByIdentity
	if errors.As(err, &retried) {
		return err
	}

	// A provider usage window (Anthropic's 5-hour / 7-day subscription limit)
	// clears in hours, not seconds: retrying only delays the error the user
	// needs to see. Fail the turn now so the executor shows it and pauses.
	// Checked before the transient-status rule below, which would otherwise
	// retry it as an ordinary 429. Matched on the marker, which survives
	// every wrap; see internal/chatmarkers.
	if kind, _, ok := chatmarkers.Extract(err.Error()); ok && kind == chatmarkers.KindProviderUsageLimit {
		// The facts the activity gathered (another account? when does the
		// provider reset? a servable fallback?) ride as details for the
		// workflow's decision. The message carries the whole chain, so the
		// cause is dropped rather than rendered a second time.
		var failure *activitytypes.UsageLimitFailure
		if errors.As(err, &failure) {
			return temporal.NewApplicationErrorWithOptions(err.Error(), "ProviderUsageLimit", temporal.ApplicationErrorOptions{
				NonRetryable: true,
				// A spent usage window is the user's to wait out, never a server fault.
				Category: temporal.ApplicationErrorCategoryBenign,
				Details:  []interface{}{failure.Facts},
			})
		}
		return temporal.NewNonRetryableApplicationError(err.Error(), "ProviderUsageLimit", err)
	}

	// Spent Reliant credit: no retry fills the wallet, so the turn fails at
	// once and the run pauses. Adding credit wakes it (capacity_wake.go), and
	// with the wallet still empty that costs one refused request, not a ladder.
	if spentReliantCredit(err) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "ProviderCreditExhaustion", err)
	}

	// An org policy's verdict (control-plane docs/design/org-policies.md
	// §5.1): never retried. A run a person is behind pauses on it, resumable
	// by another model or a policy change; an unattended run ends with it
	// (activitytypes.OrgPolicyRefusedUnattendedErrType, endsRunInsteadOfPausing),
	// and its trigger pauses once. Decided before the text rules below, which
	// would read the gateway's 403 as a bad credential.
	if refusal, ok := orgpolicy.RefusalOf(err); ok {
		errType := activitytypes.OrgPolicyRefusedErrType
		if refusal.Unattended {
			errType = activitytypes.OrgPolicyRefusedUnattendedErrType
		}
		return temporal.NewApplicationErrorWithOptions(err.Error(), errType, temporal.ApplicationErrorOptions{
			NonRetryable: true,
			// A policy the org's admins set, never a server fault.
			Category: temporal.ApplicationErrorCategoryBenign,
		})
	}

	// A prompt the provider refused as larger than the model's window. call_llm
	// already shrank the request and resent it before giving up, so resending
	// it again cannot succeed: terminal, and typed so the workflow side still
	// knows what it was after Go identity is lost to serialization. Decided by
	// identity before the text rules below: the streaming-429 rule matches
	// "429" anywhere in the text, and a token count can contain it
	// ("prompt is too long: 204291 tokens").
	if errors.Is(err, drivererrors.ErrContextOverflow) {
		return temporal.NewApplicationErrorWithOptions(err.Error(), ContextOverflowErrType,
			temporal.ApplicationErrorOptions{NonRetryable: true, Cause: err})
	}

	// Auto-classify based on error content
	errStr := strings.ToLower(err.Error())

	// Provider credit/quota exhaustion is commonly encoded as HTTP 429, but it is
	// not a backoff-style rate limit. Retrying cannot succeed until the user adds
	// provider credit, fixes billing/quota, or switches providers, so it must beat
	// the streaming-429 transient rule below.
	if drivererrors.IsProviderCreditExhaustion(err) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "ProviderCreditExhaustion", err)
	}

	// Check for specific transient error types first (before pattern matching)
	// MalformedJSONError from streaming indicates network/API issues - always retry
	if strings.Contains(errStr, "malformed json in tool input (transient)") {
		return err // Transient - Temporal will retry
	}

	// Deterministic empty-input preflight failure (e.g., Codex no input items)
	if errors.Is(err, drivererrors.ErrEmptyInput) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "TerminalError", err)
	}

	// No connected provider can serve the requested model. Only the user can
	// change that (reconnect the provider, or pick another model), so a retry
	// ladder just shows "Retrying (Attempt 2/5)" over an error that says what
	// to do. Fail once; the executor pauses and a new message retries.
	if errors.Is(err, drivererrors.ErrNoServableProvider) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "TerminalError", err)
	}

	// SDK-level JSON parsing errors during streaming accumulation
	// These occur when the API sends malformed partial JSON chunks
	//
	// Matched on the "error calling MarshalJSON" prefix rather than the failing
	// type's name, because that name is not stable across Go releases: 1.26
	// reports "json.RawMessage", 1.27 reports "*jsontext.Value" (RawMessage
	// became an alias for jsontext.Value). Keying on the type name meant the
	// "invalid character" variant fell through to the "invalid" terminal
	// pattern below and wedged the workflow permanently instead of retrying.
	if strings.Contains(errStr, "error calling marshaljson") &&
		(strings.Contains(errStr, "unexpected end of json") ||
			strings.Contains(errStr, "invalid character")) {
		return err // Transient - Temporal will retry
	}

	// Upstream LLM HTTP failures during streaming are frequently TRANSIENT and
	// must retry rather than wedge the workflow. The motivating case: a brand-new
	// user's first message can race ahead of account provisioning — before the
	// managed Reliant key + per-user LiteLLM virtual key exist, the LLM proxy
	// surfaces a 404 Not Found. That 404 would otherwise match the generic
	// "not found" terminal pattern below and pause the workflow PERMANENTLY, so
	// the chat only "recovers" when the user manually starts a fresh one — the
	// multi-minute stall observed right after signup. Classifying these upstream
	// statuses as transient lets Temporal back off and retry until provisioning
	// lands (typically seconds). 400/401/403 are deliberately excluded: a bad
	// request / auth failure is genuinely terminal and falls through below.
	if strings.Contains(errStr, "stream llm response") || strings.Contains(errStr, "failed to stream") {
		for _, status := range []string{"404", "408", "409", "425", "429", "500", "502", "503", "504"} {
			if strings.Contains(errStr, status) {
				return err // Transient upstream LLM failure - Temporal will retry
			}
		}
	}

	// Terminal errors - validation, business logic, not found, etc.
	terminalPatterns := []string{
		"not found",
		"does not exist",
		"invalid",
		"malformed",
		"forbidden",
		"unauthorized",
		"permission denied",
		"quota exceeded",
		"bad request",
		"cannot be empty",
		"cannot be nil",
		"unknown model",
		"unsupported",
		"prompt is too long", // Token limit exceeded - won't be fixed by retry
		"too many tokens",    // Alternative token limit error message
		"maximum context",    // Context length exceeded
		"context length",     // Context length error
		"reauthentication is needed",
		"application-default login",
		"refresherror",
		// User hasn't configured an API key for any matching provider
		"no available provider",
	}

	for _, pattern := range terminalPatterns {
		if strings.Contains(errStr, pattern) {
			return temporal.NewNonRetryableApplicationError(err.Error(), "TerminalError", err)
		}
	}

	// Transient errors - network, timeout, rate limit, service issues
	// These will be retried by Temporal (returned as normal errors)
	transientPatterns := []string{
		"timeout",
		"connection refused",
		"connection reset",
		"network",
		"rate limit",
		"too many requests",
		"service unavailable",
		"internal server error",
		"bad gateway",
		"gateway timeout",
		"deadline exceeded",
		"context deadline exceeded",
		"context canceled",
		"temporary failure",
		"try again",
		"no such host",
		"dial tcp",
	}

	for _, pattern := range transientPatterns {
		if strings.Contains(errStr, pattern) {
			return err // Return as-is for Temporal retry
		}
	}

	// Default: treat as transient (retryable)
	// Better to retry too much than fail permanently on recoverable errors
	return err
}

// categorizeError returns the category of an error for logging/metrics
func categorizeError(err error) string {
	if err == nil {
		return "unknown"
	}

	if errors.Is(err, drivererrors.ErrEmptyInput) {
		return "validation"
	}
	if errors.Is(err, drivererrors.ErrContextOverflow) {
		return "terminal"
	}

	if errors.Is(err, drivererrors.ErrStreamEndedEarly) {
		return "network"
	}

	// Before "not found": a database outage is what a mislabelled lookup
	// used to call a missing row (reliant#2100).
	var app *temporal.ApplicationError
	if (errors.As(err, &app) && app.Type() == DatabaseUnavailableErrType) || dbconn.Unavailable(err) {
		return "database_unavailable"
	}

	errStr := strings.ToLower(err.Error())

	if drivererrors.IsProviderCreditExhaustion(err) {
		return "terminal"
	}

	if strings.Contains(errStr, "not found") || strings.Contains(errStr, "does not exist") {
		return "not_found"
	}

	if strings.Contains(errStr, "invalid") || strings.Contains(errStr, "malformed") ||
		strings.Contains(errStr, "cannot be empty") || strings.Contains(errStr, "cannot be nil") {
		return "validation"
	}

	if strings.Contains(errStr, "rate limit") || strings.Contains(errStr, "too many requests") {
		return "rate_limit"
	}

	if strings.Contains(errStr, "reauthentication is needed") ||
		strings.Contains(errStr, "application-default login") ||
		strings.Contains(errStr, "refresherror") ||
		strings.Contains(errStr, "unauthorized") ||
		strings.Contains(errStr, "forbidden") ||
		strings.Contains(errStr, "permission denied") {
		return "auth"
	}

	if strings.Contains(errStr, "timeout") || strings.Contains(errStr, "network") ||
		strings.Contains(errStr, "connection") || strings.Contains(errStr, "deadline exceeded") ||
		strings.Contains(errStr, "no such host") || strings.Contains(errStr, "dial tcp") {
		return "network"
	}

	var terminalErr *TerminalError
	if errors.As(err, &terminalErr) {
		return "terminal"
	}

	return "unknown"
}

const (
	// activityHeartbeatInterval is how often ActivityWrapper's heartbeat loop
	// ticks while an activity runs.
	//
	// A tick is not an RPC. The SDK's temporalInvoker.Heartbeat swallows any
	// RecordHeartbeat that lands inside an open batching window entirely
	// locally (it overwrites the pending details and returns nil), so the
	// server sees one heartbeat per MaxHeartbeatThrottleInterval
	// (maxHeartbeatThrottleInterval, internal/workersetup), whatever this is.
	// Verified against SDK v1.37.0, v1.47.0 and v1.50.0 source; see
	// specs/fast-cancel-briefing.md. The tick only keeps fresh details ready
	// for the window, paces an engaged heartbeat shield and the stall warning.
	//
	// Cancellation does NOT ride on it any more. Temporal delivers a pending
	// cancellation only in a heartbeat response, which made the throttle the
	// cancel latency of every pause and interrupt; a stop is now nudged out of
	// band (stop_nudge.go), and the nudged activity asks the server directly.
	activityHeartbeatInterval = 1 * time.Second

	// activityHeartbeatTimeout is how long Temporal waits for a heartbeat before
	// declaring the activity dead and re-dispatching it. It is the recovery time
	// for a worker that died WITHOUT releasing its activities — SIGKILL, OOM,
	// crash, or an air rebuild that orphaned the process. A worker that exits
	// cleanly reports the failure itself and never reaches this deadline. It is
	// NOT on the cancellation path (stop_nudge.go is).
	//
	// Sized against the EFFECTIVE heartbeat cadence, which is the worker's
	// throttle interval: the SDK derives it as min(0.8*HeartbeatTimeout,
	// MaxHeartbeatThrottleInterval) = min(48s, 15s) = 15s. 60s leaves four
	// heartbeat windows, so a run of slow heartbeat RPCs (each has the 15s
	// window as its deadline) cannot trip a false "worker died" and re-dispatch
	// a healthy activity underneath itself — a far worse failure (a second LLM
	// request, tool calls run twice) than 30 more seconds of recovery after a
	// real crash. It was 30s against a 2s cadence; keeping 30s against 15s would
	// have left two windows, one slow RPC from a false timeout.
	//
	// Changing it is replay-safe: the SDK matches a ScheduleActivityTask
	// command to its history event by activity id and type only
	// (isCommandMatchEvent), never by timeouts, so running workflows replay
	// the new value without a version gate.
	activityHeartbeatTimeout = 60 * time.Second

	// activityStallWarnAfter is how long an activity may run before the
	// heartbeat loop starts logging that it might be stalled, and
	// activityStallWarnInterval is how often it repeats afterwards.
	//
	// Sized above the p99 LLM stream duration (137.6s across 4,039 measured
	// streams) so a legitimately slow turn stays quiet, and far below the
	// 28-43 minute hangs this exists to surface. These only control LOGGING —
	// no execution decision reads them, so an occasional warning on a genuinely
	// long activity is harmless.
	activityStallWarnAfter    = 5 * time.Minute
	activityStallWarnInterval = 5 * time.Minute

	// stepActivityMaxAttempts is the retry ladder every GRAPH STEP is
	// dispatched with (StepExecutor.activityOptions). It lives here, next to
	// the wrapper that reports attempt progress to the UI, because the wrapper
	// has to know the ladder's length and cannot always learn it from Temporal.
	//
	// ActivityInfo.RetryPolicy is documented nil-able ("If the value is nil, it
	// means the server didn't send information about retry policy … but it may
	// still be defined server-side", sdk activity.go), and in practice it IS
	// nil for these activities — measured DB-wide, 582 error rows carried
	// is_retrying:false against 13 true, because a nil policy meant
	// max_attempts was never written and the is_retrying guard short-circuited
	// to false. Every mid-ladder attempt then rendered as a terminal red error
	// instead of the calm "Retrying (Attempt 4/5)" the UI was built for.
	//
	// One constant, referenced by both the dispatch site and the reporter, is
	// what keeps the reported denominator honest: change the ladder and the
	// badge follows, with no second literal to forget. The value is shared
	// with activities through types.StepActivityMaxAttempts.
	stepActivityMaxAttempts = activitytypes.StepActivityMaxAttempts

	// routerActivityStartToClose is the router's own CallLLM dispatch timeout
	// (router_executor.go). The router shares activityHeartbeatTimeout with
	// graph steps but runs a 3-attempt ladder, so this is what tells the two
	// dispatch signatures apart in resolveMaxAttempts.
	routerActivityStartToClose = 5 * time.Minute
)

// spuriousHeartbeatCancel reports whether ctx was cancelled by a heartbeat RPC
// that merely failed locally, rather than by a real instruction to stop.
//
// The SDK cancels the activity context on ANY heartbeat error it classifies as
// retryable (internal_task_handlers.go internalHeartBeat), on the theory that a
// heartbeat which keeps failing means the activity is about to breach its
// HeartbeatTimeout anyway. That theory does not hold here. The heartbeat RPC is
// given a deadline equal to the throttle interval — floored to minRPCTimeout,
// 1s — so ONE slow round trip to the Temporal server is enough to trip it, and
// context.DeadlineExceeded converts to codes.Unknown, which is in the SDK's
// retryable set. The result is an activity killed seconds into a 30-day
// StartToCloseTimeout because a single heartbeat was slow, surfacing as
// "context canceled" from whatever DB call happened to be in flight.
//
// Genuine cancellations are distinguishable: the SDK cancels with a cause, and
// only a real server-side cancel carries a CanceledError (its own completion
// path keys off exactly this, see activityTaskHandlerImpl.Execute). Worker
// shutdown and activity pause/reset set their own distinct causes and are
// handled elsewhere. So a cause that is neither a CanceledError nor one of our
// own cancels is the SDK giving up on a healthy activity, and the work deserves
// a clean retry instead of a cancellation the workflow would treat as a pause.
//
// This deliberately does not slow cancellation down: real cancels still arrive
// on the very next heartbeat tick and are passed through untouched.
func spuriousHeartbeatCancel(ctx context.Context, workerStopCh <-chan struct{}) bool {
	if !errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	// Worker shutdown has its own rewrite with a more specific message.
	if workerStopped(workerStopCh) {
		return false
	}
	cause := context.Cause(ctx)
	if cause == nil || errors.Is(cause, context.Canceled) {
		// No distinguishing cause recorded — treat as a real cancellation so a
		// genuine pause is never mistaken for infrastructure noise.
		return false
	}
	// A real server-side cancel arrives as a CanceledError. Pause/reset are
	// legitimate stop instructions too and must not be retried.
	if temporal.IsCanceledError(cause) ||
		errors.Is(cause, activity.ErrActivityPaused) ||
		errors.Is(cause, activity.ErrActivityReset) {
		return false
	}
	return true
}

// workerStopped reports whether the activity worker has begun shutting down.
// The SDK closes this channel at the top of Worker.Stop(), so a closed channel
// means any error the activity produced after that point is shutdown fallout
// rather than a real failure of the work.
// verdictIndependentOfShutdown reports whether execErr is an answer the
// activity reached on its own — the user's error, or a terminal one — rather
// than how it unwound when the worker went away. A cancellation never is.
func verdictIndependentOfShutdown(execErr error) bool {
	if errors.Is(execErr, context.Canceled) || errors.Is(execErr, context.DeadlineExceeded) {
		return false
	}
	// RunStepReleased is benign because a rollout is not a fault, not
	// because the activity reached a user verdict independent of the drain.
	var appErr *temporal.ApplicationError
	if errors.As(execErr, &appErr) && appErr.Type() == "RunStepReleased" {
		return false
	}
	return errclass.Classify(execErr) == svcerr.ClassUser || isTerminal(execErr)
}

// heartbeatCancelError is the retryable failure of an attempt a failed
// heartbeat RPC cut short.
func heartbeatCancelError(activityType string, cause error) error {
	return temporal.NewApplicationErrorWithCause(
		fmt.Sprintf("heartbeat RPC failed while running %s; retrying", activityType),
		"HeartbeatCancel",
		cause,
	)
}

// workerShutdownError is the retryable failure of an attempt the worker's stop
// cut short.
func workerShutdownError(activityType string, cause error) error {
	return temporal.NewApplicationErrorWithCause(
		fmt.Sprintf("worker shut down while running %s; retrying on the next worker", activityType),
		"WorkerShutdown",
		cause,
	)
}

func workerStopped(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// selfSchedulingRetry is an activity error that decides its own retry: whether
// another attempt is worth it, and after how long. classifyError hands that to
// Temporal as the failure's NonRetryable flag and NextRetryDelay.
//
// Implemented by CallLLM's stalled-stream failure, whose attempts each cost a
// full stall deadline, so the step's blanket 5-attempt, seconds-apart policy
// fits it badly.
type selfSchedulingRetry interface {
	error
	RetryAfter() (delay time.Duration, retry bool)
	TemporalErrorType() string
}

// retriedByIdentity is an activity error that is always worth another attempt
// of the step's policy, whatever it, its cause or the names wrapped around it
// say: classifyError's text rules do not read it.
type retriedByIdentity interface {
	error
	RetriedByIdentity()
}

// quietRetry is a selfSchedulingRetry the chat is told nothing about: the
// retry follows at once, and no later attempt would clear a "Retrying" row.
type quietRetry interface {
	selfSchedulingRetry
	QuietRetry()
}

// isTerminal checks if an error is terminal (non-retryable)
func isTerminal(err error) bool {
	if err == nil {
		return false
	}

	// Check for TerminalError type
	var terminalErr *TerminalError
	if errors.As(err, &terminalErr) {
		return true
	}

	// An error that schedules its own retry is terminal once it declines one,
	// so the chat row stops saying "retrying" on the attempt that pauses.
	var scheduled selfSchedulingRetry
	if errors.As(err, &scheduled) {
		_, retry := scheduled.RetryAfter()
		return !retry
	}

	// Check for Temporal ApplicationError. NonRetryable is the durable signal;
	// Type is retained for older TerminalError-shaped callers.
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		return appErr.NonRetryable() || appErr.Type() == "TerminalError"
	}

	if errors.Is(err, drivererrors.ErrContextOverflow) {
		return true
	}

	// Identity beats the text rules below; see classifyError.
	if errors.Is(err, drivererrors.ErrStreamEndedEarly) {
		return false
	}

	if kind, _, ok := chatmarkers.Extract(err.Error()); ok {
		return kind == chatmarkers.KindProviderUsageLimit || kind == chatmarkers.KindReliantManagedQuotaExhausted ||
			kind == chatmarkers.KindOrgPolicyRefused
	}
	return drivererrors.IsProviderCreditExhaustion(err)
}

// ============================================================================
// ACTIVITY WRAPPER (Middleware Infrastructure)
// ============================================================================

// ActivityWrapper provides type-safe activity wrapping with middleware functionality.
//
// The wrapper preserves all middleware functionality:
// - Heartbeating for fast cancellation detection
// - Panic recovery with proper error propagation
// - Chat updates dual-write for UI tracking
// - Structured logging and observability
//
// Type conversion is handled by Temporal's serialization layer - no manual conversion needed!
type ActivityWrapper[I any, O any] struct {
	outputType reflect.Type
	name       string
	activity   func(ctx context.Context, input I) (O, error)
	repo       ActivityStore
	workflows  WorkflowRows
	workKind   lifecycle.WorkKind
	// messageWriter supplies the writer for a delegated save_message (see
	// activity_message_save.go). A func so the registry's writer is read at
	// execution time, not captured at registration.
	messageWriter func() MessageWriter
	// messageWriteRetry is how that writer's failed writes are retried.
	messageWriteRetry messageWriteRetry
	// messageSaveAfterStop is how long that save may go on once the activity
	// was stopped.
	messageSaveAfterStop time.Duration
	// observationWriter supplies the store a node's observation is recorded
	// in (activity_observe.go); nil, or a nil result, records telemetry only.
	observationWriter func() ObservationWriter
	// observeEvaluator, observeRecorder and observeClock evaluate a node's
	// observe block, emit its metrics and stamp its row. The zero values are
	// production's; tests set their own per registry.
	observeEvaluator wfobserve.Evaluator
	observeRecorder  *wfobserve.Recorder
	observeClock     func() time.Time
	// dbOutage is how long, and how often, this wrapper waits for a database
	// that stopped answering (db_outage.go).
	dbOutage dbOutagePolicy
	// outlivesHeartbeatRPCFailure runs the activity under
	// shieldFromSpuriousHeartbeatCancel, so a heartbeat RPC that merely timed
	// out does not cancel its work. Set from heartbeatRPCFailureSurvivor.
	outlivesHeartbeatRPCFailure bool
	// directHeartbeat is how the heartbeat loop heartbeats once the shield
	// has engaged, and how a stop nudge probes; nil means clientHeartbeat.
	directHeartbeat directHeartbeater
	// stopNudges supplies the stop-nudge source (stop_nudge.go). A func so
	// the registry's source is read at execution time, not at registration.
	stopNudges func() stopNudgeSource
}

// nudges returns the injected stop-nudge source, or nil.
func (w *ActivityWrapper[I, O]) nudges() stopNudgeSource {
	if w.stopNudges == nil {
		return nil
	}
	return w.stopNudges()
}

// writer returns the injected message writer, or nil.
func (w *ActivityWrapper[I, O]) writer() MessageWriter {
	if w.messageWriter == nil {
		return nil
	}
	return w.messageWriter()
}

// NewActivityWrapper creates a new type-safe activity wrapper.
//
// Parameters:
//   - name: The activity name for registration with Temporal
//   - activity: The typed activity function to wrap
//   - repo: Database repository for chat updates
func NewActivityWrapper[I any, O any](
	name string,
	activity func(ctx context.Context, input I) (O, error),
	repo ActivityStore,
) *ActivityWrapper[I, O] {
	var o O
	return &ActivityWrapper[I, O]{
		outputType:           reflect.TypeOf(o),
		name:                 name,
		activity:             activity,
		repo:                 repo,
		messageWriteRetry:    defaultMessageWriteRetry(),
		messageSaveAfterStop: MessageSaveAfterStop,
		dbOutage:             defaultDBOutagePolicy(),
	}
}

// workflowReader is the wrapper's WorkflowRows as the lifecycle package's
// WorkflowReader; nil when the wrapper has none, so the check allows.
func (w *ActivityWrapper[I, O]) workflowReader() lifecycle.WorkflowReader {
	if w.workflows == nil {
		return nil
	}
	return lifecycleReader{w.workflows}
}

// withRunEndUser is ctx carrying whom the run of input was started for
// (authz.WithRunEndUser), from the attribution the workflow put on it. An
// input with none (a run with no org, one dispatched before attribution) says
// nothing.
func withRunEndUser(ctx context.Context, input any) context.Context {
	attribution := inputAttribution(input)
	if attribution == nil {
		return ctx
	}
	return authz.WithRunEndUser(ctx, attribution.EndUserID)
}

// inputAttribution is the run attribution an activity's input carries, nil
// for none.
func inputAttribution(input any) *activitytypes.RunAttribution {
	v3, ok := input.(activitytypes.ActivityInput)
	if !ok {
		return nil
	}
	return v3.Runtime.Attribution
}

// lifecycleReader adapts a WorkflowRows to lifecycle.WorkflowReader.
type lifecycleReader struct{ workflows WorkflowRows }

func (r lifecycleReader) GetWorkflow(ctx context.Context, id string) (*db.Workflow, error) {
	return r.workflows.LoadWorkflow(ctx, id)
}

// Execute wraps the typed activity with all middleware functionality.
// This is the function that gets registered with Temporal.
//
// Temporal's serialization layer handles all type conversion automatically.
// Input comes as typed I, output goes as typed O - no manual conversion needed!
func (w *ActivityWrapper[I, O]) Execute(ctx context.Context, input I) (O, error) {
	var zeroOutput O

	// Get activity info from Temporal context
	info := activity.GetInfo(ctx)
	activityType := info.ActivityType.Name
	activityID := info.ActivityID
	attemptNumber := int(info.Attempt)
	workflowID := info.WorkflowExecution.ID
	maxAttempts := resolveMaxAttempts(info)

	// Worker shutdown (air hot-reload, k8s rollout) must unwind the activity
	// NOW, not when the activity context is cancelled.
	//
	// The SDK's ordering is the trap (sdk/internal/internal_worker.go
	// activityWorker.Stop -> baseWorker.Stop): Stop() closes the worker-stop
	// channel FIRST, then waits WorkerStopTimeout for in-flight activities, and
	// only cancels the background context that parents every activity ctx AFTER
	// that wait has already expired. So an activity that watches only ctx.Done()
	// learns about the shutdown at the exact moment the worker has given up on
	// it and is exiting — too late to report anything. Nothing reaches the
	// server, the activity task is abandoned mid-flight, and Temporal has to sit
	// out the whole HeartbeatTimeout before it can re-dispatch. That stall is
	// the "activity Heartbeat timeout" seen after every hot reload.
	//
	// Cancelling our own derived context off the stop channel inverts that: the
	// activity unwinds within its normal cancellation latency (~100ms), and the
	// worker is still alive to report the failure, so Temporal re-dispatches on
	// the next backoff instead of after the heartbeat deadline.
	//
	// The helper goroutines started below (this watcher and the heartbeat)
	// belong to this execution. Each is stopped by a deferred cancel, and
	// Execute waits for them to exit before returning: deferred first, so it
	// runs after those cancels. Without the wait they outlive the activity —
	// and in tests, the test that ran it.
	var helpers sync.WaitGroup
	defer helpers.Wait()
	workerStopCh := activity.GetWorkerStopChannel(ctx)
	var shield *heartbeatShield
	if w.outlivesHeartbeatRPCFailure {
		shield = shieldFromSpuriousHeartbeatCancel(ctx, workerStopCh, &helpers, func(cause error) {
			logging.WarnContext(ctx, "[ActivityWrapper] Heartbeat RPC failed; activity keeps running instead of abandoning its work",
				"activityType", activityType,
				"activityID", activityID,
				"attemptNumber", attemptNumber,
				"cause", cause)
		})
		ctx = shield.work
		defer shield.release()
	}
	directHeartbeat := w.directHeartbeat
	if directHeartbeat == nil {
		directHeartbeat = clientHeartbeat
	}
	ctx, cancelForWorkerStop := context.WithCancel(ctx)
	defer cancelForWorkerStop()
	// A stop nudge the server confirms cancels the work with the server's
	// verdict as the cause (followStopNudges), exactly the cause the SDK
	// path would have delivered a heartbeat window later.
	ctx, stopForNudge := context.WithCancelCause(ctx)
	defer stopForNudge(nil)
	// Whom the run was started for, for the files this activity or its
	// delegated save_message stores (chatattach.Stamp). Set before any
	// goroutine reads ctx.
	ctx = withRunEndUser(ctx, input)
	if workerStopCh != nil {
		helpers.Go(func() {
			select {
			case <-workerStopCh:
				logging.InfoContext(ctx, "[ActivityWrapper] Worker stopping, cancelling activity for fast re-dispatch",
					"activityType", activityType,
					"activityID", activityID)
				cancelForWorkerStop()
			case <-ctx.Done():
			}
		})
	}

	saveCtx, stopSaving := outliveStop(ctx, w.messageSaveAfterStop)
	defer stopSaving()

	// Extract step_id - try from input first, fall back to parsing activityID
	// The workflow engine uses activityID format "stepID-timestamp" (e.g., "tally-1234567890")
	inputInfo := extractActivityInputInfo(input)
	stepID := inputInfo.StepID
	if stepID == "" {
		// Parse step ID from activity ID (format: "stepID-timestamp")
		if idx := strings.LastIndex(activityID, "-"); idx > 0 {
			stepID = activityID[:idx]
		}
	}

	// Extract chat_id for node execution events
	chatID := extractChatID(input)

	logging.DebugContext(ctx, "[ActivityWrapper] Activity execution started",
		"activityType", activityType,
		"activityID", activityID,
		"attemptNumber", attemptNumber,
		"workflowID", workflowID,
		"stepID", stepID,
		"loopNodeID", inputInfo.LoopNodeID,
		"loopIteration", inputInfo.LoopIteration)

	startTime := time.Now()

	// Start heartbeating before any database work. Temporal's deadline is
	// already ticking: even the liveness lookup before the handler can block
	// longer than PreflightDaemonCheck's heartbeat timeout.
	heartbeatCtx, cancelHeartbeat := context.WithCancel(ctx)
	defer cancelHeartbeat() // Stop heartbeat when activity completes

	// heartbeatDetails reports elapsed time, not just liveness.
	//
	// This heartbeat proves the WORKER is alive; it has never proven the
	// activity is making progress, and a hardcoded "status: running" actively
	// obscured that difference. During the credit-exhaustion incident Temporal
	// showed a current lastHeartbeatTime beside a 34-minute-old
	// lastStartedTime for seven activities, and every surface that consulted
	// the heartbeat called them healthy. Carrying elapsed_seconds in the
	// payload makes `temporal workflow describe` show the age of the work
	// rather than the age of the ping.
	heartbeatDetails := func() map[string]interface{} {
		return map[string]interface{}{
			"activity_type":   activityType,
			"attempt":         attemptNumber,
			"status":          "running",
			"elapsed_seconds": int64(time.Since(startTime).Seconds()),
		}
	}

	// Watch for stop nudges: a stop requested for this workflow makes the
	// activity ask the server for its verdict now, instead of a heartbeat
	// window (up to maxHeartbeatThrottleInterval) later. A local activity has
	// no server-side attempt to ask about (and runs inside the workflow task
	// that a stop would cancel anyway), so it does not watch.
	if src := w.nudges(); src != nil && workflowID != "" && !info.IsLocalActivity {
		nudged, unwatch := src.Watch(workflowID)
		defer unwatch()
		helpers.Go(func() {
			followStopNudges(heartbeatCtx, nudged, stopNudgeProbes, func(rpcCtx context.Context) error {
				return directHeartbeat(rpcCtx, heartbeatDetails())
			}, func(cause error) {
				logging.InfoContext(ctx, "[ActivityWrapper] Stop nudge confirmed by the server, stopping the activity",
					"activityType", activityType,
					"activityID", activityID,
					"workflowID", workflowID,
					"cause", cause)
				stopForNudge(cause)
			})
		})
	}

	helpers.Go(func() {
		ticker := time.NewTicker(activityHeartbeatInterval)
		defer ticker.Stop()

		// nextStallWarn schedules the first "this has run a long time" log.
		// The heartbeat payload records elapsed time on every tick, but a
		// payload is only seen by someone already running `temporal workflow
		// describe`; the periodic log is what makes a stall discoverable from
		// the log directory, which is where an investigation actually starts.
		nextStallWarn := startTime.Add(activityStallWarnAfter)

		for {
			select {
			case <-heartbeatCtx.Done():
				// Activity completed or context cancelled (worker stopped)
				if ctx.Err() == context.Canceled {
					logging.DebugContext(ctx, "[ActivityWrapper] Heartbeat stopped due to worker shutdown",
						"activityType", activityType,
						"activityID", activityID)
				}
				return
			case <-ticker.C:
				// Check for cancellation before sending heartbeat
				// This helps detect worker shutdown faster
				if ctx.Err() != nil {
					logging.DebugContext(ctx, "[ActivityWrapper] Context cancelled, stopping heartbeat",
						"activityType", activityType,
						"activityID", activityID,
						"error", ctx.Err())
					return
				}

				// A long elapsed time is deliberately NOT turned into a
				// failure here: withholding a heartbeat would make Temporal
				// re-dispatch the activity, and for CallLLM that means a
				// second in-flight request to the provider. Bounding the hang
				// belongs at the transport layer, where
				// llm.ErrStreamContentStalled now ends it. heartbeatDetails is
				// the diagnostic half of that fix.
				elapsed := time.Since(startTime)
				details := heartbeatDetails()
				if shield != nil && shield.engaged() {
					// The SDK path can no longer report a cancel for this
					// attempt (see shieldFromSpuriousHeartbeatCancel), so
					// heartbeat directly and let the verdict stop the work.
					now := time.Now()
					if err := shield.heartbeat(now, directHeartbeat, details); err != nil {
						var failingFor time.Duration
						if !shield.failingSince.IsZero() {
							failingFor = now.Sub(shield.failingSince).Round(time.Second)
						}
						logging.WarnContext(ctx, "[ActivityWrapper] Direct heartbeat failed",
							"activityType", activityType,
							"activityID", activityID,
							"attemptNumber", attemptNumber,
							"failingFor", failingFor,
							"stopsWork", realStopInstruction(err),
							"error", err)
					}
				} else {
					activity.RecordHeartbeat(ctx, details)
				}

				if now := time.Now(); now.After(nextStallWarn) {
					nextStallWarn = now.Add(activityStallWarnInterval)
					logging.WarnContext(ctx, "[ActivityWrapper] Activity still running after a long interval; it may be stalled",
						"activityType", activityType,
						"activityID", activityID,
						"workflowID", workflowID,
						"chatID", chatID,
						"stepID", stepID,
						"elapsed", elapsed.Round(time.Second))
				}
			}
		}
	})

	// Belt-and-suspenders: if Temporal is executing AGENT work for this
	// workflow, the workflow IS running. Ensure the DB agrees. This is a fast
	// no-op when already marked Running, and self-heals stale status otherwise.
	//
	// Restricted to agent work for the same reason the stopped-run guard is.
	// Lifecycle work runs precisely WHILE a run is stopped (that is how it
	// resumes), and observability work reports on a run that may already have
	// stopped — letting either one assert "this run is running" would undo a
	// pause the user just asked for. Only agent work executing is real proof
	// the run is live.
	//
	// Skipped when the context is already cancelled (pause/shutdown in
	// progress), for the same reason.
	if w.repo != nil && chatID != "" && ctx.Err() == nil && w.workKind == lifecycle.AgentWork {
		w.repo.EnsureWorkflowRunning(ctx, workflowID, chatID)
	}

	// Emit node execution "started" event for UI streaming
	w.emitNodeExecutionEvent(ctx, "started", false, stepID, inputInfo, activityType, chatID, workflowID, activityID, &startTime, nil, nil, nil, nil)

	// Setup defer for panic recovery
	var execErr error
	defer func() {
		// Recover from panics
		if r := recover(); r != nil {
			// An ERROR record located at the panicking frame, with its stack
			// and type: the issues worker groups it by where it panicked.
			observe.LogPanic(ctx, slog.Default(), "[ActivityWrapper] Activity panicked", r,
				slog.String("activityType", activityType),
				slog.String("activityID", activityID),
				slog.String("workflowID", workflowID),
				slog.String("chatID", chatID),
				slog.String("stepID", stepID),
				slog.Int("attemptNumber", attemptNumber))

			// Best-effort: Write error event to chat_updates on panic
			panicErr := fmt.Errorf("panic: %v", r)
			w.writeErrorEvent(ctx, input, activityType, activityID, attemptNumber, workflowID, panicErr, maxAttempts)

			// Emit node execution "failed" event
			endTime := time.Now()
			duration := endTime.Sub(startTime).Milliseconds()
			errMsg := panicErr.Error()
			w.emitNodeExecutionEvent(ctx, "failed", false, stepID, inputInfo, activityType, chatID, workflowID, activityID, &startTime, &endTime, &duration, nil, &errMsg)

			// Re-panic to propagate to Temporal
			panic(r)
		}
	}()

	// Nothing runs for a stopped run. The lifecycle package owns what that
	// means and which work is exempt; this boundary only asks.
	//
	// NON-RETRYABLE on purpose: being stopped is not a fault, and retrying
	// would recreate the very loop the rule exists to break. Temporal records
	// the activity as failed, the loop unwinds, and the run settles at its
	// stopped status instead of burning turns.
	if decision := lifecycle.MayExecuteWork(ctx, w.workflowReader(), workflowID, w.workKind); !decision.Allowed {
		logging.WarnContext(ctx, "[ActivityWrapper] Refusing to execute activity for a stopped workflow",
			"activityType", activityType,
			"workflowID", workflowID,
			"chatID", chatID,
			"stopReason", decision.Reason,
			"retryable", decision.Retryable)
		msg := fmt.Sprintf("workflow is stopped (%s); not executing %s", decision.Reason, activityType)
		if decision.Retryable {
			// The status row may be a stale read mid-resume; a plain error
			// lets Temporal retry, and the next attempt sees the updated row.
			return zeroOutput, errors.New(msg)
		}
		// Benign: the run being stopped (a user's pause or stop) is not a
		// fault, so the workflow layers that pass this failure up log it at
		// the user-error level (errclass), not as "[Workflow Runtime] Failed
		// with error" (prod 23295ad3).
		return zeroOutput, temporal.NewApplicationErrorWithOptions(msg, "WorkflowStopped", temporal.ApplicationErrorOptions{
			NonRetryable: true,
			Category:     temporal.ApplicationErrorCategoryBenign,
		})
	}

	// Heartbeats and stop nudges can now cancel the context during the DB
	// work above. Don't start agent work after a stop (preflight could wake
	// a machine). Lifecycle and reporting handlers keep their cleanup paths.
	var result O
	usedCtx, used := commandusage.Collect(ctx)
	if cause := context.Cause(ctx); cause != nil && w.workKind == lifecycle.AgentWork {
		if realStopInstruction(cause) {
			return zeroOutput, cause
		}
		execErr = cause // Let the existing shutdown and heartbeat-RPC retry handling run.
	} else {
		result, execErr = w.activity(usedCtx, withLiveTranscript(input))
		execErr = markTextOnlyUserError(execErr)
	}

	// Calculate execution duration
	endTime := time.Now()
	durationMs := endTime.Sub(startTime).Milliseconds()

	// One row per attempt, whatever the outcome: what the step was given and
	// how it ended. See stepAttempt.
	recordAttempt := func(output interface{}, err error) {
		w.writeStepExecution(ctx, stepAttempt{
			WorkflowID:   workflowID,
			StepID:       stepID,
			ActivityType: activityType,
			Scope:        inputInfo,
			Attempt:      attemptNumber,
			Args:         recordedArgs(input),
			Output:       output,
			Err:          err,
			DurationMs:   durationMs,
			Usage:        used.Total(),
		})
	}

	// The worker going away is infrastructure churn, not a failure of this step,
	// and whatever error the activity unwound with describes the cancellation
	// rather than the cause. Rewrite it to an explicitly retryable
	// WorkerShutdown error so it can never be mistaken for a user pause: a
	// context.Canceled surfacing as a Temporal CanceledError would park the
	// chat until the user manually resumes. Skip the chat-visible error event
	// and Sentry too — the user should see the step retry, not a red error for a
	// rebuild they triggered.
	// Same reasoning for a heartbeat that failed locally: the activity was
	// healthy and the cancellation is an artifact of the heartbeat RPC's own
	// deadline, so retry the step rather than letting a bogus context.Canceled
	// reach the workflow and park the chat. See spuriousHeartbeatCancel.
	if execErr != nil && spuriousHeartbeatCancel(ctx, workerStopCh) {
		logging.WarnContext(ctx, "[ActivityWrapper] Activity cancelled by a failed heartbeat RPC, returning retryable error",
			"activityType", activityType,
			"activityID", activityID,
			"attemptNumber", attemptNumber,
			"durationMs", durationMs,
			"cause", context.Cause(ctx),
			// Our own heartbeat RPC failed, not the caller going away: a
			// server-side condition that stays a WARN, which the
			// context.Canceled it unwound with would otherwise lower.
			"error", svcerr.WithClass(execErr, svcerr.ClassServer))
		recordAttempt(nil, execErr)
		return zeroOutput, heartbeatCancelError(activityType, execErr)
	}

	// Only an error the shutdown can have caused, though: a verdict that does
	// not depend on the worker — the user's error, or one already terminal —
	// is what the activity found, and the next worker would find it again.
	// Rewritten, a workflow name that does not exist was retried as a
	// shutdown and lost the class that keeps it off ERROR (prod 5fc6fce4,
	// 23295ad3).
	if execErr != nil && workerStopped(workerStopCh) && !verdictIndependentOfShutdown(execErr) {
		logging.InfoContext(ctx, "[ActivityWrapper] Activity aborted by worker shutdown, returning retryable error",
			"activityType", activityType,
			"activityID", activityID,
			"attemptNumber", attemptNumber,
			"durationMs", durationMs,
			"error", execErr)
		recordAttempt(nil, execErr)
		return zeroOutput, workerShutdownError(activityType, execErr)
	}

	// The database did not answer: hold this attempt until it does, so one
	// outage costs one attempt of the step's ladder however long it lasts,
	// and the retry runs as soon as the database is back (db_outage.go). Not
	// for a local activity, which would hold its workflow task with it, nor
	// once the activity's own context has ended.
	if execErr != nil && ctx.Err() == nil && !info.IsLocalActivity && dbconn.Unavailable(execErr) {
		execErr = w.awaitDatabase(ctx, workflowID, activityType, activityID, execErr)
		endTime = time.Now()
		durationMs = endTime.Sub(startTime).Milliseconds()
	}

	if execErr != nil {
		// The activity's own context ended first — its start-to-close or
		// heartbeat timeout fired, or it was cancelled — and execErr is how the
		// work unwound: whatever DB call or RPC it was in failed with
		// "context deadline exceeded". That is a cancellation, not a fault of
		// the operation, so it is one WARN naming the activity and the
		// operation that was cut off (the DB layer logs it at DEBUG). A
		// starved worker made every activity fail this way on 2026-10-23,
		// and the ERRORs pointed at Postgres, which was idle.
		ctxEnded := ctx.Err() != nil
		// Terminal as Temporal will see it: classifyError (applied by
		// wrapActivity on the way out) makes some errors terminal by their
		// text. This is the one line that reports the failure, so it judges
		// by the same verdict; wrapActivity does not log it again.
		terminal := isTerminal(execErr) || isTerminal(classifyError(execErr))
		// Whether this line is the failure's ERROR report, which the
		// workflow layers it passes through then do not repeat
		// (alreadyReported). A user's or a canceled error is lowered from
		// ERROR by the logger's class policy, so it is not one.
		reportedAtErr := false
		switch {
		case ctxEnded:
			logging.WarnContext(ctx, "[ActivityWrapper] Activity context ended before it finished",
				"activityType", activityType,
				"activityID", activityID,
				// The operation that was cut off is what the error names
				// ("allocate chat update sequence: context deadline exceeded").
				// A plain cancel (a user's pause) classifies as canceled and
				// the logger lowers it; a deadline stays WARN.
				"error", execErr,
				"ctxErr", ctx.Err(),
				"cause", context.Cause(ctx),
				"attemptNumber", attemptNumber,
				"durationMs", durationMs)
		case terminal && reportedOnTheRun(activityType, classifyError(execErr)):
			// A verdict on the user's workflow or machine, which the run
			// reports (see reportedOnTheRun): a warning.
			logging.WarnContext(ctx, "[ActivityWrapper] Activity execution failed",
				"activityType", activityType,
				"activityID", activityID,
				"workflowID", workflowID,
				"chatID", chatID,
				"stepID", stepID,
				"error", execErr,
				"errorCategory", categorizeError(execErr),
				"attemptNumber", attemptNumber,
				"durationMs", durationMs)
		case terminal:
			// Terminal errors stay at Error level: each is an issue — unless
			// the error is classed as the user's, or as the other end going
			// away (a machine that disconnected), which the process logger's
			// error-class policy (logging.withReporting, errclass.Library)
			// lowers to INFO from the "error" attribute. Pinned by
			// logging's TestWithReporting_TerminalActivityFailureLevelFollowsClass.
			reportedAtErr = keepsErrorLevel(execErr)
			logging.ErrorContext(ctx, "[ActivityWrapper] Activity execution failed",
				"activityType", activityType,
				"activityID", activityID,
				"workflowID", workflowID,
				"chatID", chatID,
				"stepID", stepID,
				"error", execErr,
				"errorCategory", categorizeError(execErr),
				"attemptNumber", attemptNumber,
				"durationMs", durationMs)
		default:
			// Warn for non-terminal errors (e.g. YAML validation failures,
			// missing API keys) so they don't become issues.
			logging.WarnContext(ctx, "[ActivityWrapper] Activity execution failed",
				"activityType", activityType,
				"activityID", activityID,
				"error", execErr,
				"attemptNumber", attemptNumber,
				"durationMs", durationMs)
		}

		// Best-effort: Write error event to chat_updates. Not once the step
		// was told to stop: the user's own pause is not an error, and nobody
		// waits for this attempt.
		var quiet quietRetry
		if !errors.As(execErr, &quiet) && !toldToStop(ctx, workerStopCh) {
			w.writeErrorEvent(ctx, input, activityType, activityID, attemptNumber, workflowID, execErr, maxAttempts)
		}

		// Best-effort: Write step execution record for history tracking
		recordAttempt(nil, execErr)

		// Emit node execution "failed" event for UI streaming
		errMsg := execErr.Error()
		w.emitNodeExecutionEvent(ctx, "failed", false, stepID, inputInfo, activityType, chatID, workflowID, activityID, &startTime, &endTime, &durationMs, nil, &errMsg)

		if reportedAtErr {
			return zeroOutput, markReportedAtError(execErr)
		}
		return zeroOutput, execErr
	}

	// Rule 1: the node's save_message is written here, by the executor of
	// the node, before the result is handed back. A write that cannot be
	// completed fails the activity so Temporal retries it; the message is
	// never silently dropped.
	//
	// What a stop means for the message is decided in saveActivityMessage.
	if saveErr := w.saveActivityMessage(ctx, saveCtx, workerStopCh, input, inputInfo, info, result); saveErr != nil {
		logging.WarnContext(ctx, "[ActivityWrapper] Node save_message failed; failing the activity so it retries",
			"activityType", activityType,
			"activityID", activityID,
			"stepID", stepID,
			"attemptNumber", attemptNumber,
			"error", saveErr)
		// A stop is no error of the step's, whoever stopped it. Unless it was
		// told to stop, the step is retried, and must not read as cancelled.
		stopped := true
		switch {
		case toldToStop(ctx, workerStopCh):
		case spuriousHeartbeatCancel(ctx, workerStopCh):
			saveErr = heartbeatCancelError(activityType, saveErr)
		case workerStopped(workerStopCh) && !verdictIndependentOfShutdown(saveErr):
			saveErr = workerShutdownError(activityType, saveErr)
		default:
			stopped = false
		}
		if !stopped {
			w.writeErrorEvent(ctx, input, activityType, activityID, attemptNumber, workflowID, saveErr, maxAttempts)
		}
		recordAttempt(nil, saveErr)
		errMsg := saveErr.Error()
		w.emitNodeExecutionEvent(ctx, "failed", false, stepID, inputInfo, activityType, chatID, workflowID, activityID, &startTime, &endTime, &durationMs, nil, &errMsg)
		return zeroOutput, saveErr
	}

	// Rule 3: the node's observe block is evaluated and recorded here, by
	// the executor of the node, after its message is saved (a failed save
	// retried above, so nothing is observed twice) and while the result is
	// still whole. It never fails the activity (activity_observe.go).
	if ctx.Err() == nil {
		w.observeNode(ctx, input, inputInfo, info, result, durationMs)
	}

	// Rule 2: message-only fields were persisted with the message above (or
	// had no message to go to); either way they never go back to the
	// workflow.
	clearMessageOnlyFields(&result)

	logging.DebugContext(ctx, "[ActivityWrapper] Activity execution completed",
		"activityType", activityType,
		"activityID", activityID,
		"success", true,
		"attemptNumber", attemptNumber,
		"durationMs", durationMs)

	// Best-effort: Write step execution record for history tracking
	recordAttempt(result, nil)

	// Emit node execution "completed" event for UI streaming
	// Try to extract exit_code from result for run steps
	var exitCode *int
	resultMap := toMapInterface(result)
	if resultMap != nil {
		if ec, ok := resultMap["exit_code"]; ok {
			switch v := ec.(type) {
			case float64:
				ecInt := int(v)
				exitCode = &ecInt
			case int:
				exitCode = &v
			case int64:
				ecInt := int(v)
				exitCode = &ecInt
			}
		}
	}
	// `skipped` is stamped on the output by the activity that records the skip,
	// so this reads the output rather than matching on an activity name.
	w.emitNodeExecutionEvent(ctx, "completed", model.IsSkippedOutput(resultMap), stepID, inputInfo, activityType, chatID, workflowID, activityID, &startTime, &endTime, &durationMs, exitCode, nil)

	return result, nil
}

// activityErrorEventID is the DEDUP KEY for one activity's whole retry series.
//
// chat_updates are collapsed per entity_id by
// store.SnapshotUpdateHeads ("last write per entity wins"), and the
// frontend's error log dedups by id too (applyErrorUpdates replaces in place).
// A freshly generated uuid per call — which is what this used to be — opted out
// of both: every attempt landed under its own id, so ONE failing activity
// rendered as three stacked rows in the transcript ("Retrying (Attempt 1/3)",
// "Retrying (Attempt 2/3)", "Attempt 3/3") instead of a single error whose
// badge advances.
//
// Keying on the activity gives retries a stable id, so they update one row.
// activity_id is stable across attempts of the same activity (Temporal reuses
// it — attempt_number is the part that varies) and unique per activity within a
// run, so genuinely distinct failures still get distinct rows.
//
// workflowID is included because activity ids restart at 1 for each new run,
// including a continue-as-new successor: without it, a later run's first
// activity would overwrite the earlier run's recorded error.
func activityErrorEventID(workflowID, activityID string) string {
	if activityID == "" {
		// Nothing stable to key on (Temporal always sets an activity id, but a
		// blank one here would silently merge unrelated failures into one row).
		return "activity-error-" + uuid.New().String()
	}
	return fmt.Sprintf("activity-error-%s-%s", workflowID, activityID)
}

// exhaustionErrorEventID is the id a retry-exhaustion error must be written
// under so it REPLACES the failing activity's error row instead of adding a
// second one beside it.
//
// When the ladder is exhausted the workflow emits its own error through the
// WorkflowError activity, describing the same failure the wrapper already
// recorded under activityErrorEventID. Minting a fresh uuid there opted out of
// every dedup path — the frontend's dedup-by-id and the server's
// store.SnapshotUpdateHeads both collapse per entity id — so the
// final attempt rendered TWICE, 19ms apart, as two stacked banners for one
// failure. Reusing the series id makes the exhaustion row the last write to
// that entity, which is exactly what "last write per entity wins" should
// resolve to: the terminal state of that activity.
//
// The activity id comes from Temporal's own *ActivityError, which carries the
// id the SERVER assigned ("1", "2", …). It is deliberately NOT taken from
// RunningStep.ActivityID: that field is set to node.GetId() for backwards
// compat (step_executor.go), so keying on it would produce a step-named id that
// no wrapper row ever used, and the duplicate would survive.
//
// Returns "" when the error is not an activity failure (so no series row
// exists to replace) — the caller then leaves the id unset and WriteWorkflowError
// mints one, which is right for an error that is its own event.
func exhaustionErrorEventID(workflowID string, err error) string {
	var activityErr *temporal.ActivityError
	if !errors.As(err, &activityErr) {
		return ""
	}
	activityID := activityErr.ActivityID()
	if activityID == "" {
		return ""
	}
	return activityErrorEventID(workflowID, activityID)
}

// infrastructureActivityMaxAttempts is the ladder the non-graph dispatches
// configure. Kept as one constant so the reporter and the dispatch sites cannot
// drift apart silently.
const infrastructureActivityMaxAttempts int32 = 3

// preflightActivityMaxAttempts is the ladder waitForDaemon dispatches
// PreflightDaemonCheck with. A check reports "still waiting" with a successful
// result, and every failure it decides itself is non-retryable
// (handlers.PreflightDaemonCheckFailedErrType), so what this retries is a
// lost heartbeat or a worker that died mid-slice, and a database that did not
// answer. It carries its own heartbeat timeout (not the graph-step one), so
// the named switch in resolveMaxAttempts is what reaches it.
const preflightActivityMaxAttempts int32 = 3

// humanWaitCreateMaxAttempts is the ladder approval_flow.go dispatches
// ApprovalCreate with and question_flow.go QuestionCreate. Neither carries a
// heartbeat, so the named switch in resolveMaxAttempts is what reaches them.
// Before it did, every failed attempt (a chat whose row another writer held
// past the 30s timeout) rendered as a terminal red error card while the
// activity still had attempts to come.
const humanWaitCreateMaxAttempts int32 = 3

// machineResumeWakeMaxAttempts: MachineResumeWake is dispatched once
// (machine_resume_wake.go); a failure is reported as final.
const machineResumeWakeMaxAttempts int32 = 1

// inlineSaveMessageMaxAttempts is the ladder executeSaveMessageInline
// dispatches SaveMessage with (save_message.go). It is 5, NOT the
// infrastructure 3 — the previous reporter's doc comment asserted 3 and was
// simply wrong, which is part of why this function was mis-reporting.
const inlineSaveMessageMaxAttempts int32 = 5

// resolveMaxAttempts is the length of the retry ladder this activity is running
// on, or 0 when it genuinely cannot be determined.
//
// The server's answer wins whenever there is one: it is authoritative, and it
// may differ from what the workflow asked for. When it is absent — the nil case
// the SDK documents, and the case that actually occurs here — fall back to the
// ladder the dispatch site configured.
//
// # Why this is keyed on activity TYPE, not on timeout shape
//
// The previous version inferred the ladder from a SIGNATURE MATCH on
// HeartbeatTimeout + StartToCloseTimeout. Two problems, both of which reached
// users:
//
//  1. It only recognised StepExecutor.activityOptions. Inline SaveMessage sets
//     a 30s StartToCloseTimeout and NO heartbeat, so it missed the match and
//     resolved to 0 — and 0 makes activityIsRetrying return false. A
//     SaveMessage failure with four attempts still to come was therefore
//     written to chat_updates as is_retrying:false and rendered in the
//     transcript as a TERMINAL red error reading "Attempt 1". Observed exactly
//     that against a recoverable SQLSTATE 40001.
//  2. The signature is not a property of the ladder. Any dispatch that happens
//     to share a timeout shape inherits the wrong denominator, and a graph node
//     declaring `timeout: 5m` silently fell out of the match entirely.
//
// Activity type plus the router's distinguishing timeout is a fact about the
// dispatch, not a coincidence of its timeouts, so it stays correct when someone
// changes a timeout. The one genuine ambiguity is CallLLM, which really is
// dispatched on two different ladders (the router's 3 and a graph step's 5);
// routerActivityStartToClose is what tells those apart, and it is referenced by
// the router rather than duplicated as a literal.
//
// 0 means unknown, and unknown must stay unknown: the caller omits max_attempts
// and leaves is_retrying false rather than guessing a failure is recoverable.
// activityIsRetrying reports whether this failure still has an attempt coming,
// which is what decides between the calm "Retrying (Attempt 4/5)" affordance
// and a terminal red error in the transcript.
//
// An unknown ladder length (0, see resolveMaxAttempts) means NOT retrying. That
// is the conservative direction on purpose: claiming a dead failure is still
// retrying leaves the user waiting for a turn that will never come, whereas the
// reverse merely under-sells a recovery that speaks for itself when it lands.
func activityIsRetrying(attemptNumber int, maxAttempts int32, err error) bool {
	return maxAttempts > 0 && int32(attemptNumber) < maxAttempts && !isTerminal(err)
}

func resolveMaxAttempts(info activity.Info) int32 {
	// The server is authoritative when it tells us anything.
	if info.RetryPolicy != nil && info.RetryPolicy.MaximumAttempts > 0 {
		return info.RetryPolicy.MaximumAttempts
	}

	// A graph step carries the heartbeat StepExecutor.activityOptions sets.
	// The router shares that heartbeat but runs its own shorter ladder, so its
	// fixed StartToCloseTimeout is what separates the two.
	if info.HeartbeatTimeout == activityHeartbeatTimeout {
		if info.StartToCloseTimeout == routerActivityStartToClose {
			return infrastructureActivityMaxAttempts
		}
		return stepActivityMaxAttempts
	}

	// No heartbeat: one of the infrastructure dispatches. These are named
	// rather than shape-matched, because their timeouts are incidental.
	switch info.ActivityType.Name {
	case "PreflightDaemonCheck":
		return preflightActivityMaxAttempts
	case "MachineResumeWake":
		return machineResumeWakeMaxAttempts
	case "SaveMessage":
		return inlineSaveMessageMaxAttempts
	case "ApprovalCreate", "QuestionCreate":
		return humanWaitCreateMaxAttempts
	case PreflightRequirementsActivityName,
		MachinePreflightActivityName,
		"WorkflowError",
		"ValidateThreadOwnership",
		"WorkflowStatus",
		"EmitStreamFinalized",
		"DrainAgentMessages",
		"Cleanup",
		machinepool.PlaceRunActivityName:
		return infrastructureActivityMaxAttempts
	}

	return 0
}

// errorEventWriteTimeout bounds writeErrorEvent's detached write.
const errorEventWriteTimeout = 5 * time.Second

// writeErrorEvent writes an error event to chat_updates when an activity fails.
// This is a best-effort write - it will not fail the activity if the write fails.
// Only writes errors if chat_id can be extracted from the input.
//
// IMPORTANT: The write runs on a context detached from the activity's, with its
// own errorEventWriteTimeout, because the activity context may already have
// ended — often that IS the failure. Using it would fail the write too.
func (w *ActivityWrapper[I, O]) writeErrorEvent(
	ctx context.Context,
	input I,
	activityType string,
	activityID string,
	attemptNumber int,
	workflowID string,
	err error,
	maxAttempts int32,
) {
	// Extract chat_id from input if available
	chatID := extractChatID(input)
	if chatID == "" {
		logging.DebugContext(ctx, "[ActivityWrapper] Skipping error event write - no chat_id in input",
			"activityType", activityType,
			"activityID", activityID)
		return
	}

	errorID := activityErrorEventID(workflowID, activityID)
	if isProviderSwitchHold(err) {
		// The workflow's visible hold card and every held retry are the
		// same event, not one wrapper card plus another workflow card.
		if thread := extractThread(input); thread != "" {
			errorID = "provider-switch-hold/" + chatID + "/" + thread
		}
	}

	// Build error data matching the ErrorUpdate interface expected by frontend
	// See frontends/web/src/types/streaming.ts ErrorUpdate interface
	isRetrying := activityIsRetrying(attemptNumber, maxAttempts, err)
	errorData := map[string]interface{}{
		"update_type":    "error",
		"id":             errorID,
		"chat_id":        chatID,
		"activity_type":  activityType,
		"activity_id":    activityID,
		"error_message":  err.Error(),
		"timestamp":      time.Now().UTC().Format(time.RFC3339Nano),
		"attempt_number": attemptNumber,
		"workflow_id":    workflowID,
		"is_retrying":    isRetrying,
	}

	// The UI prefers error_summary and falls back to the raw message, so
	// supplying one here is what stops a user seeing four layers of Go
	// wrapping around "SQLSTATE 40001" in a red card. The raw text stays on
	// error_message for debugging — this is presentation, not redaction.
	//
	// Infrastructure failures had no summary before: every producer of this
	// field was an LLM path, so a storage-layer error fell through to the raw
	// string by default.
	if summary := extractActivityFailureSummary(activityType, err); summary != "" {
		errorData["error_summary"] = summary
	}
	// Scope the error to the thread that produced it. Omitted entirely when
	// the activity has no thread: absent means chat-level work, which the
	// timeline files under the main thread.
	if thread := extractThread(input); thread != "" {
		errorData["thread"] = thread
	}
	if maxAttempts > 0 {
		errorData["max_attempts"] = int(maxAttempts)
	}

	// Marshal to JSON
	errorDataJSON, marshalErr := json.Marshal(errorData)
	if marshalErr != nil {
		logging.ErrorContext(ctx, "[ActivityWrapper] Failed to marshal error event data",
			"activityType", activityType,
			"activityID", activityID,
			"marshalError", marshalErr)
		return
	}

	// The write gets its own short deadline, detached from the activity's:
	// the activity context is often the very thing that ended (that is the
	// failure being reported), and the UI only learns of the failure through
	// this row. WithoutCancel keeps the trace and log attributes.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), errorEventWriteTimeout)
	defer cancel()

	// Best-effort write to chat_updates
	if writeErr := w.repo.CreateChatUpdate(writeCtx, chatID, db.UpdateTypeError, errorID, string(errorDataJSON)); writeErr != nil {
		// Running out of its own deadline is the same starvation that failed
		// the activity, already reported: WARN. So is a database that is not
		// answering — the outage the activity's own failure (and the database
		// wait in Execute) already reports; one PgBouncer blip was 68 ERROR
		// issues of this line (prod 7efd1855). Anything else is a fault.
		logFn := logging.ErrorContext
		if errors.Is(writeErr, context.DeadlineExceeded) || dbconn.Unavailable(writeErr) {
			logFn = logging.WarnContext
		}
		logFn(ctx, "[ActivityWrapper] Failed to write error event to chat_updates",
			"activityType", activityType,
			"activityID", activityID,
			"chatID", chatID,
			"errorID", errorID,
			"writeError", writeErr)
		return
	}

	logging.InfoContext(ctx, "[ActivityWrapper] Successfully wrote error event to chat_updates",
		"activityType", activityType,
		"activityID", activityID,
		"chatID", chatID,
		"errorID", errorID,
		"attemptNumber", attemptNumber)
}

// nodeStatusFor is the node's state, given the lifecycle event that produced it
// and whether the node was skipped.
//
// The two are different questions and only the second can say a node did not
// run. A skipped node's activity completes normally, so eventType alone reports
// it as COMPLETED — which is why NodeStatusSkipped sat in the proto and in
// db.models with nothing ever assigning it, and why `workflow watch` printed
// "✓ node review completed" for a reviewer that was configured off.
func nodeStatusFor(eventType string, skipped bool) db.NodeExecutionStatus {
	if skipped {
		return db.NodeStatusSkipped
	}
	switch eventType {
	case "started":
		return db.NodeStatusRunning
	case "completed":
		return db.NodeStatusCompleted
	case "failed":
		return db.NodeStatusFailed
	case "cancelled":
		return db.NodeStatusCancelled
	default:
		return db.NodeStatusRunning
	}
}

// emitNodeExecutionEvent emits a node execution event for UI streaming.
// This is a best-effort write - it will not fail the activity if the write fails.
func (w *ActivityWrapper[I, O]) emitNodeExecutionEvent(
	ctx context.Context,
	eventType string,
	// skipped marks a node whose condition evaluated false. Its activity ran to
	// completion — so the LIFECYCLE event really is "completed" — but the node's
	// work never happened. Those are two different facts and the event carries
	// both: event_type is the lifecycle, status is the verdict. Reporting only
	// the lifecycle is how `workflow watch` printed "✓ node review completed"
	// for a reviewer that never ran.
	skipped bool,
	nodeID string,
	// scope is where in the graph this node ran: its enclosing loop and
	// iteration, and its dotted node path.
	scope activityInputInfo,
	nodeType string,
	chatID string,
	workflowID string,
	activityID string,
	startedAt *time.Time,
	completedAt *time.Time,
	durationMs *int64,
	exitCode *int,
	errorMessage *string,
) {
	// Skip if we don't have the required IDs
	if chatID == "" || nodeID == "" {
		logging.DebugContext(ctx, "[ActivityWrapper] Skipping node execution event - missing chat_id or node_id",
			"chatID", chatID,
			"nodeID", nodeID,
			"eventType", eventType)
		return
	}

	status := nodeStatusFor(eventType, skipped)

	// Determine node type from activity type (strip V2_ prefix if present)
	cleanNodeType := strings.TrimPrefix(nodeType, "")
	// Map activity types to workflow node types
	switch {
	case strings.HasPrefix(cleanNodeType, "ExecuteAgent"):
		cleanNodeType = "agent"
	case strings.HasPrefix(cleanNodeType, "ExecuteRunStep"):
		cleanNodeType = model.NodeTypeRun
	case strings.HasPrefix(cleanNodeType, "ExecuteApproval"):
		cleanNodeType = model.NodeTypeApproval
	case strings.HasPrefix(cleanNodeType, "CallLLM"):
		cleanNodeType = "llm_call"
	case strings.HasPrefix(cleanNodeType, "ExecuteTools"):
		cleanNodeType = "tools"
	case strings.HasPrefix(cleanNodeType, "SaveMessage"):
		cleanNodeType = model.NodeTypeSaveMessage
	case strings.Contains(cleanNodeType, "."):
		// Action steps with dot notation - extract the prefix as category
		cleanNodeType = "action"
	}

	// Build node execution state
	nodeState := &db.NodeExecutionState{
		NodeID:     nodeID,
		NodeType:   cleanNodeType,
		Status:     status,
		WorkflowID: workflowID,
		ChatID:     chatID,
		ActivityID: &activityID,
	}

	if startedAt != nil {
		nodeState.StartedAt = startedAt
	}
	if completedAt != nil {
		nodeState.CompletedAt = completedAt
	}
	if durationMs != nil {
		nodeState.DurationMs = durationMs
	}
	if exitCode != nil {
		nodeState.ExitCode = exitCode
	}
	if errorMessage != nil {
		nodeState.ErrorMessage = errorMessage
	}
	// A node inside a loop runs once per iteration under the same node id, so
	// the event names the loop and the iteration it belongs to. Without them
	// iteration 2's "started" is indistinguishable from a late replay of
	// iteration 1's, which is why the viewer never showed a loop body running.
	if scope.LoopNodeID != "" {
		loopNodeID, iteration := scope.LoopNodeID, scope.LoopIteration
		nodeState.ParentNodeID = &loopNodeID
		nodeState.Iteration = &iteration
	}
	// The node path attributes an activity deep inside a sub-workflow (a
	// reviewer's call_llm, say) to the loop-body node that contains it, which
	// is the node the diagram draws.
	if scope.NodePath != "" {
		nodeState.Metadata = map[string]string{"node_path": scope.NodePath}
	}

	// Survives the activity's cancellation, stays in its trace.
	writeCtx, cancel := detachedWriteContext(ctx)
	defer cancel()

	// Best-effort write to chat_updates
	if err := w.repo.EmitNodeExecutionEvent(writeCtx, eventType, nodeState); err != nil {
		logging.WarnContext(ctx, "[ActivityWrapper] Failed to emit node execution event",
			"eventType", eventType,
			"nodeID", nodeID,
			"chatID", chatID,
			"error", err)
		return
	}

	logging.DebugContext(ctx, "[ActivityWrapper] Emitted node execution event",
		"eventType", eventType,
		"nodeID", nodeID,
		"nodeType", cleanNodeType,
		"status", status,
		"workflowID", workflowID)
}

// extractChatID attempts to extract chat_id from various input formats.
// Returns empty string if chat_id is not found.
func extractChatID(input interface{}) string {
	return extractInputString(input, "chat_id", "ChatID")
}

// extractInputString pulls a named string out of an activity input, whether
// that input is a bare map, a flat struct, or the v3 types.ActivityInput shape
// that carries the identifiers one level down inside its RuntimeContext.
//
// The one-level descent is what makes activity failures visible at all. Every
// v3 activity is dispatched as ActivityInput{Runtime, Node}, and chat_id and
// thread live on Runtime — so a top-level-only scan answered "" for all of
// them, writeErrorEvent bailed out with "no chat_id in input", and NOT ONE
// activity error ever reached the chat. Measured over a day of worker logs: 26
// error events attempted, 26 skipped, 0 written — while
// frontends/web/src/components/Chat/WorkflowErrorMessage.tsx sat fully built, retry
// states and all, and never rendered once.
//
// That is how a chat can stop dead with nothing on screen: the failure is real,
// the transport is real, the renderer is real, and the id that connects them is
// one struct deeper than the lookup went.
//
// Depth is capped at one level. The identifiers are exactly one hop away by
// contract; an unbounded walk would start guessing at unrelated nested structs
// and answer with whatever it found first.
func extractInputString(input interface{}, jsonName, goName string) string {
	return extractInputStringAtDepth(input, jsonName, goName, 1)
}

func extractInputStringAtDepth(input interface{}, jsonName, goName string, depth int) string {
	if input == nil {
		return ""
	}

	if inputMap, ok := input.(map[string]interface{}); ok {
		if v, ok := inputMap[jsonName].(string); ok && v != "" {
			return v
		}
	}

	val := reflect.ValueOf(input)
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return ""
		}
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return ""
	}

	// Own fields first: a nested struct must never shadow the input's own
	// answer, whichever order the fields happen to be declared in.
	for i := 0; i < val.NumField(); i++ {
		field := val.Type().Field(i)
		fieldVal := val.Field(i)
		if fieldVal.Kind() != reflect.String {
			continue
		}
		if jsonTag := field.Tag.Get("json"); jsonTag != "" {
			if strings.Split(jsonTag, ",")[0] == jsonName {
				if v := fieldVal.String(); v != "" {
					return v
				}
			}
		}
		if field.Name == goName || field.Name == jsonName {
			if v := fieldVal.String(); v != "" {
				return v
			}
		}
	}

	if depth <= 0 {
		return ""
	}

	for i := 0; i < val.NumField(); i++ {
		fieldVal := val.Field(i)
		if fieldVal.Kind() == reflect.Pointer {
			if fieldVal.IsNil() {
				continue
			}
			fieldVal = fieldVal.Elem()
		}
		if fieldVal.Kind() != reflect.Struct || !fieldVal.CanInterface() {
			continue
		}
		if v := extractInputStringAtDepth(fieldVal.Interface(), jsonName, goName, depth-1); v != "" {
			return v
		}
	}

	return ""
}

// extractThread pulls the thread an activity was working on out of its input,
// so the error event it produces can be scoped to that thread.
//
// Without it an activity error carries no thread and cannot be shown on the
// thread that raised it. Observed: runs of DrainAgentMessages and later
// EnqueueAgentMessage failures rendered at the top of a spawn thread that did
// not exist when they happened.
//
// An input that implements ThreadScopedInput answers for itself; every other
// input is read by its "thread" field.
//
// Returns "" when the input has no thread, which is the honest answer for a
// genuinely chat-level activity (title generation, the daemon preflight). The
// timeline files those under the main thread — so an activity that runs on a
// spawn and reports "" has its failure shown on the wrong thread.
func extractThread(input interface{}) string {
	if scoped, ok := input.(ThreadScopedInput); ok {
		return scoped.ActivityThread()
	}
	return extractInputString(input, "thread", "Thread")
}

// ThreadScopedInput is implemented by an activity input that knows which
// thread ran it but does not carry it in a field named "thread".
//
// The case that needs it holds two threads: EnqueueAgentMessage names
// from_thread_id and to_thread_id, and only the activity knows it runs on the
// sender. A field lookup cannot pick between them, and guessing by field name
// would quietly pick wrong the next time an input grew a second thread.
type ThreadScopedInput interface {
	ActivityThread() string
}

// activityInputInfo holds common fields extracted from activity inputs for tracking.
type activityInputInfo struct {
	ChatID        string
	StepID        string
	WorkflowID    string
	LoopNodeID    string // The loop node that spawned this activity (if any)
	LoopIteration int    // The iteration index within the loop (0-indexed, -1 if not in loop)
	// NodePath is the node's fully-qualified dotted graph position
	// ("attempt.review.agent_loop.call_llm"), when the input carries one. It
	// is what lets a consumer of the node event attribute an activity deep in
	// a sub-workflow to the loop-body node that contains it.
	NodePath string
	// RunID is the run the activity works for: its RuntimeContext.Telemetry's
	// root run id (a spawned sub-agent's RootRunID, else the run's own
	// RunID), "" when the input names no run. Recorded on the step's row
	// (step_executions.run_id), it is what tells this run's attempts from an
	// earlier run's on the same reused workflow id (run_outcome.go).
	RunID string
}

// extractActivityInputInfo extracts common fields from a typed input using JSON.
// This is needed because we don't know the exact type at compile time.
func extractActivityInputInfo(input interface{}) activityInputInfo {
	info := activityInputInfo{
		LoopIteration: -1, // Default to -1 to indicate "not in a loop"
	}

	// Use JSON to convert to map and extract fields
	jsonBytes, err := json.Marshal(input)
	if err != nil {
		return info
	}

	var m map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &m); err != nil {
		return info
	}

	// A v3 activity input marshals as {"runtime": {...}, "node": {...}}, so the
	// identifiers this reads are one object down. Without the descent every v3
	// activity reported an empty step_id and workflow_id, which is why the
	// per-step audit trail is empty: writeStepExecution skips a row it cannot
	// key, so step_executions has ZERO rows for chats the new runtime ran. A
	// stopped chat then has no durable record of which step it stopped on.
	m = withNestedInputKeys(m)

	if chatID, exists := m["chat_id"]; exists {
		if chatIDStr, ok := chatID.(string); ok {
			info.ChatID = chatIDStr
		}
	}
	if stepID, exists := m["step_id"]; exists {
		if stepIDStr, ok := stepID.(string); ok {
			info.StepID = stepIDStr
		}
	}
	if workflowID, exists := m["workflow_id"]; exists {
		if workflowIDStr, ok := workflowID.(string); ok {
			info.WorkflowID = workflowIDStr
		}
	}
	if loopNodeID, exists := m["loop_node_id"]; exists {
		if loopNodeIDStr, ok := loopNodeID.(string); ok {
			info.LoopNodeID = loopNodeIDStr
		}
	}
	if loopIter, exists := m["loop_iteration"]; exists {
		switch v := loopIter.(type) {
		case float64:
			info.LoopIteration = int(v)
		case int:
			info.LoopIteration = v
		case int64:
			info.LoopIteration = int(v)
		}
	}
	// types.RuntimeContext marshals loop_iteration with omitempty, so a v3
	// input in a loop's FIRST iteration arrives with a loop_node_id and no
	// loop_iteration at all. Read literally that is the "not in a loop" -1,
	// and every iteration-0 step row and node event was filed under -1: the
	// workflow viewer could not find iteration 0's steps, and the timeline's
	// "-save" sibling join (which matches loop_iteration exactly) dropped
	// them. A loop node id is the authoritative "in a loop" signal, so an
	// absent iteration beside it can only mean 0.
	if info.LoopNodeID != "" && info.LoopIteration < 0 {
		info.LoopIteration = 0
	}
	if nodePath, ok := m["node_path"].(string); ok {
		info.NodePath = nodePath
	}
	info.RunID = telemetryRunID(m)
	return info
}

// telemetryRunID is the root run id of the RunTelemetry in an activity input
// (types.RuntimeContext.Telemetry), "" when it carries none. The telemetry is
// an object, which withNestedInputKeys does not lift, so it is read where a v3
// input holds it (runtime.telemetry) or where a flat one does (telemetry).
func telemetryRunID(m map[string]interface{}) string {
	tel, _ := m["telemetry"].(map[string]interface{})
	if tel == nil {
		if rt, ok := m["runtime"].(map[string]interface{}); ok {
			tel, _ = rt["telemetry"].(map[string]interface{})
		}
	}
	if tel == nil {
		return ""
	}
	if root, ok := tel["root_run_id"].(string); ok && root != "" {
		return root
	}
	run, _ := tel["run_id"].(string)
	return run
}

// withNestedInputKeys returns m with the scalar keys of its one-level-nested
// objects folded in, so a caller reading well-known identifiers finds them
// whether the input is flat or wrapped.
//
// A key already present at the top level always wins, and among nested objects
// the first one carrying a key wins — the input's own answer is never
// overwritten by something found deeper. Only strings and numbers are lifted;
// nested objects and arrays stay where they are rather than colliding with a
// same-named field one level up.
func withNestedInputKeys(m map[string]interface{}) map[string]interface{} {
	// Sorted so that two nested objects offering the same key resolve the same
	// way on every call — map iteration order would make the winner a coin flip
	// and the resulting logs unreproducible.
	outerKeys := make([]string, 0, len(m))
	for k := range m {
		outerKeys = append(outerKeys, k)
	}
	sort.Strings(outerKeys)

	var merged map[string]interface{}
	for _, ok := range outerKeys {
		nested, isObj := m[ok].(map[string]interface{})
		if !isObj {
			continue
		}
		for k, nv := range nested {
			switch nv.(type) {
			case string, float64, bool:
			default:
				continue
			}
			if _, exists := m[k]; exists {
				continue
			}
			if merged == nil {
				merged = make(map[string]interface{}, len(m)+len(nested))
				for mk, mv := range m {
					merged[mk] = mv
				}
			}
			if _, exists := merged[k]; exists {
				continue
			}
			merged[k] = nv
		}
	}
	if merged == nil {
		return m
	}
	return merged
}

// toMapInterface converts an interface to map[string]interface{} if possible.
func toMapInterface(v interface{}) map[string]interface{} {
	if m, ok := v.(map[string]interface{}); ok {
		return m
	}

	// Try JSON round-trip for structs
	jsonBytes, err := json.Marshal(v)
	if err != nil {
		return nil
	}

	var m map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &m); err != nil {
		return nil
	}
	return m
}

// bestEffortWriteTimeout bounds a bookkeeping write made after the activity's
// own context may already be over.
const bestEffortWriteTimeout = 5 * time.Second

// detachedWriteContext is the context for a best-effort bookkeeping write that
// must outlive the activity's cancellation: it drops ctx's deadline and
// cancellation (context.WithoutCancel) and sets its own, but keeps ctx's
// values. Those values are the trace — the RunActivity span the Temporal
// tracing interceptor opened — so the write's ORM and SQL spans stay children
// of the activity. context.Background() here made every one of them a
// one-span root trace with no parent.
func detachedWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), bestEffortWriteTimeout)
}

// writeStepExecution writes a step execution record for workflow history tracking.
// This enables CEL expressions to query step history (e.g., size(history.filter(exit_code != 0)) >= 3).
func (w *ActivityWrapper[I, O]) writeStepExecution(ctx context.Context, attempt stepAttempt) {
	workflowID, stepID, activityType := attempt.WorkflowID, attempt.StepID, attempt.ActivityType
	// Skip if we don't have the required IDs
	if workflowID == "" || stepID == "" {
		logging.DebugContext(ctx, "[ActivityWrapper] Skipping step execution write - missing workflow_id or step_id",
			"workflowID", workflowID,
			"stepID", stepID,
			"activityType", activityType)
		return
	}

	exec := buildStepExecution(attempt)
	verdict := recordedVerdict{ExitCode: exec.ExitCode, Success: exec.Success}

	// Detach from the activity's cancellation, not from its values. The
	// activity context may be cancelled or about to be cancelled, which could
	// cause the write to fail, so the write gets its own deadline; but it keeps
	// the activity's span, so the INSERT is a child of RunActivity instead of
	// an orphan `orm.CreateStepExecution` root trace (detachedWriteContext).
	writeCtx, cancel := detachedWriteContext(ctx)
	defer cancel()

	// Best-effort write to step_executions (don't fail activity if this fails)
	if err := w.repo.CreateStepExecution(writeCtx, exec); err != nil {
		logging.ErrorContext(ctx, "[ActivityWrapper] Failed to create step execution",
			"error", err,
			"workflowID", workflowID,
			"stepID", stepID,
			"activityType", activityType)
	} else {
		logging.DebugContext(ctx, "[ActivityWrapper] Step execution recorded",
			"workflowID", workflowID,
			"stepID", stepID,
			"activityType", activityType,
			"success", ptr.From(verdict.Success),
			"durationMs", attempt.DurationMs)
	}
}

// buildStepExecution assembles the step_executions row for one activity
// outcome. Split out from writeStepExecution so what the row CLAIMS is
// testable without a database — the claim is the part that was wrong.
func buildStepExecution(attempt stepAttempt) *db.StepExecution {
	// Marshal the output once and reuse it for both the stored JSON and the
	// verdict, instead of round-tripping through encoding/json twice.
	var outputJSON *string
	var outputMap map[string]interface{}
	if attempt.Output != nil {
		if jsonBytes, err := json.Marshal(attempt.Output); err == nil {
			outputJSON = ptr.Of(string(jsonBytes))
			_ = json.Unmarshal(jsonBytes, &outputMap)
		}
	}

	verdict := deriveRecordedVerdict(outputMap, attempt.Err)

	var loopNodeID *string
	var loopIteration *int64
	if attempt.Scope.LoopNodeID != "" {
		loopNodeID = ptr.Of(attempt.Scope.LoopNodeID)
		loopIteration = ptr.Of(int64(attempt.Scope.LoopIteration))
	}
	var attemptNumber *int32
	if attempt.Attempt > 0 {
		attemptNumber = ptr.Of(int32(attempt.Attempt))
	}
	var nodePath *string
	if attempt.Scope.NodePath != "" {
		nodePath = ptr.Of(attempt.Scope.NodePath)
	}
	var runID *string
	if attempt.Scope.RunID != "" {
		runID = ptr.Of(attempt.Scope.RunID)
	}

	return &db.StepExecution{
		ID:            uuid.New().String(),
		WorkflowID:    attempt.WorkflowID,
		StepID:        attempt.StepID,
		ActivityName:  attempt.ActivityType,
		OutputJSON:    outputJSON,
		ExitCode:      verdict.ExitCode,
		Success:       verdict.Success,
		DurationMs:    ptr.Of(attempt.DurationMs),
		LoopNodeID:    loopNodeID,
		LoopIteration: loopIteration,
		InputJSON:     attempt.Args,
		ErrorMessage:  recordedError(attempt.Err),
		Attempt:       attemptNumber,
		NodePath:      nodePath,
		RunID:         runID,

		CPUMs:           attempt.Usage.CPUMs,
		PeakMemoryBytes: attempt.Usage.PeakMemoryBytes,
		WrittenBytes:    attempt.Usage.WrittenBytes,
		// No .UTC(): created_at is timestamptz, so the offset is preserved and
		// normalized on the way in and a local time stores the same instant.
		// This site is where the two-basis bug was found — it wrote local time
		// into a `timestamp without time zone` column while workflows wrote UTC
		// into another — and adding one more .UTC() would have left the next
		// call site free to make the same mistake.
		CreatedAt: time.Now(),
	}
}

// recordedVerdict is what a step_executions row records about whether the step
// passed: the exit code when there is one, and success.
//
// A skipped node is NOT distinguished here. It does not need to be: the row
// already carries an exact discriminator — activity_name = SkippedStep and
// output_json = {"skipped": true} — and adding a third state to `success` would
// mean a reader had to learn a new encoding beside a discriminator that already
// exists. The fix for "a skip reads as a pass" belongs where readers actually
// look, which is the node execution event (see emitNodeExecutionEvent) and the
// `workflow status` renderer.
type recordedVerdict struct {
	ExitCode *int64
	Success  *bool
}

// deriveRecordedVerdict decides what a step execution row claims about its step,
// from the activity's already-marshalled output map and its error.
//
// outputMap is the activity output as JSON sees it; nil when the activity
// produced no output (the error path) or produced something that is not a JSON
// object.
func deriveRecordedVerdict(outputMap map[string]interface{}, execErr error) recordedVerdict {
	var v recordedVerdict
	if ec, ok := outputMap["exit_code"]; ok {
		switch n := ec.(type) {
		case int:
			v.ExitCode = ptr.Of(int64(n))
		case int64:
			v.ExitCode = ptr.Of(n)
		case float64:
			v.ExitCode = ptr.Of(int64(n))
		}
	}

	switch {
	case execErr != nil:
		v.Success = ptr.Of(false)
	case v.ExitCode != nil:
		v.Success = ptr.Of(*v.ExitCode == 0)
	default:
		v.Success = ptr.Of(true)
	}
	return v
}

// NOTE: writeActivityUpdate has been removed.
// Activity status updates were written to chat_updates with update_type='activity_status',
// but this is not in the allowed list of update_types (message, approval, thread, tool_call,
// streaming_delta, workflow_status, error) and caused constraint violations.
// These updates were also never consumed by the UI, as confirmed in BACKEND_CLEANUP_AUDIT.md.
// Temporal already tracks all activity execution state, so these dual-writes were redundant.

// ============================================================================
// ACTIVITY REGISTRY
// ============================================================================

// ActivityRegistry manages activity registration and wrapping with middleware
// Similar to tool registry but for Temporal activities
type ActivityRegistry struct {
	repo       ActivityStore
	workflows  WorkflowRows
	activities map[string]interface{} // activity name -> wrapped activity function
	// instances is each activity as registered, before wrapping (Instances).
	instances   map[string]any
	outputTypes map[string]reflect.Type // activity name -> output type for schema introspection
	// messageWriter writes a node's delegated save_message; see SetMessageWriter.
	messageWriter MessageWriter
	// observationWriter stores a node's observation; see SetObservationWriter.
	observationWriter ObservationWriter
	// observeEvaluator, observeRecorder and observeClock are copied into each
	// wrapper at registration (zero: production's). Tests set them.
	observeEvaluator wfobserve.Evaluator
	observeRecorder  *wfobserve.Recorder
	observeClock     func() time.Time
	// messageWriteRetry is the retry policy for messageWriter's writes,
	// copied into each wrapper at registration. Tests shrink it per registry.
	messageWriteRetry messageWriteRetry
	// messageSaveAfterStop is MessageSaveAfterStop; a test sets its own.
	messageSaveAfterStop time.Duration
	// dbOutage is the database-outage ride-out every wrapper applies, copied
	// into each at registration. Tests give theirs a virtual clock.
	dbOutage dbOutagePolicy
	// directHeartbeat is how an engaged heartbeat shield heartbeats and a
	// stop nudge probes, copied into each wrapper at registration. Tests
	// replace it per registry.
	directHeartbeat directHeartbeater
	// stopNudges is the stop-nudge source every wrapper watches; see
	// SetStopNudges. nil leaves cancellation to the regular heartbeat.
	stopNudges stopNudgeSource
}

// ActivityRegistryDeps is what an ActivityRegistry is built from.
type ActivityRegistryDeps struct {
	// Store takes every wrapper's liveness, step, node-event and error writes.
	Store ActivityStore
	// Workflows reads the run's workflow row for the stopped-run check and
	// the database-outage probe.
	Workflows WorkflowRows
}

// NewActivityRegistry creates a new activity registry
func NewActivityRegistry(deps ActivityRegistryDeps) *ActivityRegistry {
	return &ActivityRegistry{
		repo:                 deps.Store,
		workflows:            deps.Workflows,
		activities:           make(map[string]interface{}),
		instances:            make(map[string]any),
		outputTypes:          make(map[string]reflect.Type),
		messageWriteRetry:    defaultMessageWriteRetry(),
		messageSaveAfterStop: MessageSaveAfterStop,
		dbOutage:             defaultDBOutagePolicy(),
		directHeartbeat:      clientHeartbeat,
	}
}

// RegisterActivity registers ordinary AGENT work — the activities that advance
// a conversation. This is the guarded kind: a stopped run refuses it.
//
// If what you are registering only reports state (see RegisterObservability-
// Activity) or changes the run's own status (see RegisterLifecycleActivity),
// use those instead. Registering reporting work here is what previously got
// EmitToolCallStatus blocked on paused runs, blinding the UI at exactly the
// moment a user was trying to understand why their chat had stopped.
func RegisterActivity[TInput any, TOutput any](
	registry *ActivityRegistry,
	act TypedActivity[TInput, TOutput],
) {
	registerActivityInternal(registry, act, lifecycle.AgentWork)
}

// RegisterLifecycleActivity registers work that changes or repairs the run's
// OWN state: status writes, checkpoints, cleanup, the error explaining why it
// stopped.
//
// Exempt from the stopped-run rule, and it must be — this is how a stopped run
// reports, repairs and un-stops itself. The activity that writes "started" on
// resume is itself issued by a run still marked stopped.
func RegisterLifecycleActivity[TInput any, TOutput any](
	registry *ActivityRegistry,
	act TypedActivity[TInput, TOutput],
) {
	registerActivityInternal(registry, act, lifecycle.LifecycleWork)
}

// RegisterObservabilityActivity registers work that only REPORTS what already
// happened — tool call status, stream markers, execution events.
//
// Exempt from the stopped-run rule. Suppressing it stops no work (the work is
// already done or already stopped); it only hides the outcome from the user.
func RegisterObservabilityActivity[TInput any, TOutput any](
	registry *ActivityRegistry,
	act TypedActivity[TInput, TOutput],
) {
	registerActivityInternal(registry, act, lifecycle.ObservabilityWork)
}

func registerActivityInternal[TInput any, TOutput any](
	registry *ActivityRegistry,
	act TypedActivity[TInput, TOutput],
	kind lifecycle.WorkKind,
) {
	name := act.Name()
	wrappedFn := wrapActivity(registry, name, act.Execute, kind, outlivesHeartbeatRPCFailure(act))

	// Store the wrapped function and output type
	registry.activities[name] = wrappedFn
	if registry.instances == nil {
		registry.instances = map[string]any{}
	}
	registry.instances[name] = act

	// Store output type for schema introspection (enables GetOutputDefaults)
	var o TOutput
	registry.outputTypes[name] = reflect.TypeOf(o)

	// Register input/output types with schema for static validation.
	// This enables validation of activity input field names and output field references.
	//
	// NOTE: Some activities (e.g., V2_CallLLM) pre-register in init() with flat input types
	// to allow workflows to use args like `model: "claude-4-sonnet"` instead of nested
	// `node: { model: "..." }`. Don't overwrite those registrations.
	var i TInput
	schema.RegisterActivityTypeIfAbsent(name, reflect.TypeOf(i), reflect.TypeOf(o))
}

// wrapActivity builds the function registered with Temporal for one activity:
// the ActivityWrapper (heartbeat, panic recovery, step rows, node events, the
// delegated save_message, message-only stripping) plus error classification.
func wrapActivity[TInput any, TOutput any](
	registry *ActivityRegistry,
	name string,
	execute func(context.Context, TInput) (TOutput, error),
	kind lifecycle.WorkKind,
	outlivesHeartbeatRPCFailure bool,
) func(context.Context, TInput) (TOutput, error) {
	// Create an ActivityWrapper that handles:
	// - Heartbeating for fast cancellation detection
	// - Panic recovery with proper error propagation
	// - Chat updates dual-write for UI tracking
	// - Structured logging and observability
	wrapper := NewActivityWrapper(name, execute, registry.repo)
	wrapper.workflows = registry.workflows
	wrapper.workKind = kind
	wrapper.outlivesHeartbeatRPCFailure = outlivesHeartbeatRPCFailure
	wrapper.directHeartbeat = registry.directHeartbeat
	wrapper.stopNudges = func() stopNudgeSource { return registry.stopNudges }
	wrapper.messageWriter = func() MessageWriter { return registry.messageWriter }
	wrapper.observationWriter = func() ObservationWriter { return registry.observationWriter }
	wrapper.observeEvaluator = registry.observeEvaluator
	wrapper.observeRecorder = registry.observeRecorder
	wrapper.observeClock = registry.observeClock
	wrapper.messageWriteRetry = registry.messageWriteRetry
	wrapper.messageSaveAfterStop = registry.messageSaveAfterStop
	wrapper.dbOutage = registry.dbOutage

	// Wrap with error classification middleware
	// The function signature matches what Temporal expects for typed activities
	return func(ctx context.Context, input TInput) (TOutput, error) {
		// Pre-execution middleware (logging)
		// Start/complete are logged once, by ActivityWrapper.Execute.
		logger := getActivityLogger(ctx)

		// Execute the activity wrapper (handles middleware)
		output, err := wrapper.Execute(ctx, input)

		// Post-execution middleware - Smart error handling
		if err != nil {
			// Classify and handle the error
			classified := classifyError(err)
			category := categorizeError(err)
			terminal := isTerminal(classified)

			// ActivityWrapper.Execute already reported this failure, once, at
			// the level its verdict deserves (it applies the same
			// classification, including reportedOnTheRun). Logging it again here made every terminal
			// failure two ERROR issues — "[ActivityWrapper] Activity execution
			// failed" and this one (prod 48b45b13 + c0323499, 89 + 12 events of
			// the same refusals) — so this line is DEBUG detail only.
			logger.Debug("[Workflow Runtime Registry] Activity failed",
				"activity", name, "error", err, "category", category, "is_terminal", terminal)

			// Return the classified error (terminal or transient), as ONE
			// failure. Temporal will handle retry logic based on error type.
			return output, flattenForTemporal(classified)
		}

		return output, nil
	}
}

// reportedOnTheRun reports whether a terminal activity failure is a verdict
// about the user's workflow or machine rather than a fault in ours, so it is a
// warning, not an error an operator is alerted to:
//
//   - FailStep: the workflow's own {{ }} expression or node config cannot run
//     (a missing key, a CEL cost limit). The run fails with it and says so.
//   - the run step's classified transport outcomes (RunStep* types): the
//     user's machine never took the command, stopped answering, or the retry
//     was refused because it may have run. The step's machine is the user's;
//     the run reports which one and why.
func reportedOnTheRun(activityName string, classified error) bool {
	if activityName == failStepActivityName {
		return true
	}
	var app *temporal.ApplicationError
	return errors.As(classified, &app) && strings.HasPrefix(app.Type(), "RunStep")
}

// Instances is each registered activity by name, as it was registered, for
// wiring checks. The map is a copy.
func (r *ActivityRegistry) Instances() map[string]any {
	return maps.Clone(r.instances)
}

// RegisterWithWorker registers all activities with a Temporal worker
func (r *ActivityRegistry) RegisterWithWorker(w worker.Worker) {
	for name, activityFn := range r.activities {
		w.RegisterActivityWithOptions(activityFn, activity.RegisterOptions{
			Name: name,
		})
		// wrapActivity logs every error the activity returns, at the level
		// it chose; the SDK's own echo of it is a duplicate.
		rtemporal.DeclareSelfReportingActivity(name)
	}
}

// Get retrieves a registered activity by name
func (r *ActivityRegistry) Get(name string) (interface{}, error) {
	activity, ok := r.activities[name]
	if !ok {
		return nil, fmt.Errorf("activity not found: %s", name)
	}
	return activity, nil
}

// List returns all registered activity names
func (r *ActivityRegistry) List() []string {
	names := make([]string, 0, len(r.activities))
	for name := range r.activities {
		names = append(names, name)
	}
	return names
}

// GetOutputDefaults returns the zero-value fields for an activity's output type.
// This is used to ensure source data has all expected fields before CEL evaluation,
// preventing "no such key" errors when workflows reference optional fields.
//
// The returned map contains all fields from the output struct with their zero values
// (nil for pointers/slices, 0 for numbers, "" for strings, etc.)
func (r *ActivityRegistry) GetOutputDefaults(activityName string) (map[string]interface{}, error) {
	outputType, ok := r.outputTypes[activityName]
	if !ok {
		return nil, fmt.Errorf("activity not found: %s", activityName)
	}

	// Handle nil type (shouldn't happen but be safe)
	if outputType == nil {
		return make(map[string]interface{}), nil
	}

	// Create zero value of the output type
	var zeroValue reflect.Value
	if outputType.Kind() == reflect.Pointer {
		zeroValue = reflect.New(outputType.Elem())
	} else {
		zeroValue = reflect.New(outputType).Elem()
	}

	// Marshal to JSON and back to get map with all fields
	jsonBytes, err := json.Marshal(zeroValue.Interface())
	if err != nil {
		return nil, fmt.Errorf("failed to marshal zero value: %w", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &result); err != nil {
		return nil, fmt.Errorf("failed to unmarshal to map: %w", err)
	}

	return result, nil
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// getActivityLogger gets the Temporal activity logger
func getActivityLogger(ctx context.Context) log.Logger {
	return activity.GetLogger(ctx)
}

// ============================================================================
// EXAMPLE USAGE
// ============================================================================

/*
// Define a typed activity
type ProcessMessageActivity struct {
	repo processMessageStore // declares only the methods this activity calls
	llm  llm.Client
}

type ProcessMessageInput struct {
	MessageID string
	ChatID    string
}

type ProcessMessageOutput struct {
	ResponseMessageID string
	HasToolCalls      bool
	ToolCalls         []string
}

func (a *ProcessMessageActivity) Name() string {
	return "ProcessMessage"
}

func (a *ProcessMessageActivity) Execute(ctx context.Context, input ProcessMessageInput) (ProcessMessageOutput, error) {
	// Pure business logic - no state management!
	// Middleware handles logging, state tracking, etc.

	// ... implementation ...

	return ProcessMessageOutput{
		ResponseMessageID: "msg-123",
		HasToolCalls:      true,
		ToolCalls:         []string{"tool-1", "tool-2"},
	}, nil
}

// Register it
registry := NewActivityRegistry(ActivityRegistryDeps{Store: repo, Workflows: workflows})
RegisterActivity(registry, &ProcessMessageActivity{repo: repo, llm: llmClient})

// Register with Temporal worker
registry.RegisterWithWorker(worker)
*/

// The stopped-workflow guard formerly lived here as workflowIsStopped. It now
// lives in internal/workflow/lifecycle, which owns what "stopped" means and
// which work is exempt; see the call in Execute.
