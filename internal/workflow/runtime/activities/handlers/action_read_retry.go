// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"go.temporal.io/sdk/activity"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// A read (a manifest's `mutates: false`) that failed for a transient reason,
// a result with is_error and retryable, gets ONE more try before the graph
// hears of it. A write is never tried again: its failure does not say that
// nothing was written.
//
// As a rate limit does (action_rate_limit.go), it fails the attempt, so
// Temporal retries the step on the ladder and timeout it already has, after
// the ladder's own first interval. Activity attempts are the only counter, so
// "one more try" means: only the step's FIRST attempt is tried again. A later
// attempt (the one after this retry, a rate-limit wait, or a worker that was
// lost) answers the graph with what it got, so this adds at most one attempt
// to a step, however the failures are mixed.
//
// With no further try the action answers exactly as it did before this
// existed. A rate limit is not this function's: rateLimitRetry waits it out,
// and one nothing marked for that wait answers at once, because trying again a
// second later is not waiting. A retryable 4xx is such a limit: a 429, the 403
// GitHub and Google send for a spent quota, Twilio's 400 with code 20429.
// Slack's 200 `ratelimited` is not told apart from its other transient 200
// errors, so it has the one more try too.

// readRetryErrType is the Temporal failure type of a read waiting for its
// second try.
const readRetryErrType = "IntegrationReadRetry"

// readRetryError is the failure of a first attempt that will be tried again
// (the runtime's selfSchedulingRetry). Its text carries only the status: the
// runtime classifies errors, and words them for the chat, by their text, and
// the provider's words are not about the workflow's own activity.
type readRetryError struct{ status int }

func (e *readRetryError) Error() string {
	if e.status == 0 {
		return "integration read got no answer; trying once more"
	}
	return fmt.Sprintf("integration read failed with HTTP %d; trying once more", e.status)
}

// RetryAfter retries after the step's retry policy's interval (no delay of
// its own).
func (e *readRetryError) RetryAfter() (time.Duration, bool) { return 0, true }

// TemporalErrorType names this failure on the workflow side.
func (e *readRetryError) TemporalErrorType() string { return readRetryErrType }

// QuietRetry keeps the attempt off the chat (the runtime's quietRetry). The
// step still records it.
func (e *readRetryError) QuietRetry() {}

// readRetry is the error that makes Temporal try a failed read once more, or
// nil when the call answers the graph now: it writes, it did not fail for a
// transient reason, it was refused with a 4xx, its context ended, it is not running
// as an activity, or this is not the first of at least two attempts.
func readRetry(ctx context.Context, spec *reliantv1.ActionSpec, res *httpaction.Result) *readRetryError {
	if spec.GetMutates() || res == nil || !res.IsError || !res.Retryable ||
		(res.StatusCode >= http.StatusBadRequest && res.StatusCode < http.StatusInternalServerError) {
		return nil
	}
	// A context that ended (a pause, a worker stopping) is why the call
	// failed, not the provider.
	if ctx.Err() != nil || !activity.IsActivity(ctx) || !triesReadAgain(activity.GetInfo(ctx)) {
		return nil
	}
	return &readRetryError{status: res.StatusCode}
}

// triesReadAgain reports whether a read failing on this attempt has its one
// more try: it is the first of at least two.
func triesReadAgain(info activity.Info) bool {
	return max(info.Attempt, 1) == 1 && stepMaxAttempts(info) >= 2
}
