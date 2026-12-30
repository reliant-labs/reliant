// Copyright (c) 2026 Reliant Labs
package writeledger

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/linearissue"
)

// A step's write that was cut off after its request may have gone out (its
// time ran out, its worker died) is not sent again by the step's next attempt.
//
// The ledger is how the next attempt knows. The id of a step's row is derived
// from the scheduled execution and the attempt, so an attempt finds exactly
// the rows of the attempts before it: never those of another iteration, a
// parallel branch, a resumed step or a run started afresh, which are other
// executions. An attempt the provider refused (a rate limit) wrote nothing and
// does not hold the next one back.

// CutOffError is a write that was not sent, because an earlier attempt of the
// same step may have sent it.
type CutOffError struct {
	// WentThrough is true when the provider confirmed the earlier attempt's
	// write, and only its answer was lost.
	WentThrough bool
	// RanOutOfTime is true when the earlier attempt ended because the step's
	// own time was up.
	RanOutOfTime bool
}

// ranOutOfTime opens the recorded error of a write whose step's time was up
// before the call returned. The next attempt reads it, so changing it would
// make a step retried across a deploy end as though its worker had died.
const ranOutOfTime = "the step ran out of time: "

func (e *CutOffError) Error() string {
	if e.WentThrough {
		return "not sent: an earlier attempt of this step already made this write"
	}
	return "not sent: an earlier attempt of this step may have made this write"
}

// UnreadError is a write that was not sent, because the ledger could not say
// whether an earlier attempt of the same step had sent it.
type UnreadError struct{ Err error }

func (e *UnreadError) Error() string {
	return "not sent: could not read whether an earlier attempt of this step sent this write: " + e.Err.Error()
}

func (e *UnreadError) Unwrap() error { return e.Err }

// writeIDSpace is the namespace of the ids writeID derives. Changing it would
// let a step retried across a deploy send its write again.
var writeIDSpace = uuid.MustParse("0c5d2e0b-6f0e-4a53-9a63-5d2f7b1c8e94")

// writeID is the id of the row for one attempt of a step's write, and a random
// one for a call no step execution makes (an agent's tool, a push).
func writeID(site httpaction.CallSite, integration, action string, attempt int32) string {
	if site.ExecutionKey == "" || attempt < 1 {
		return uuid.NewString()
	}
	name := strings.Join([]string{site.ExecutionKey, integration, action, strconv.Itoa(int(attempt))}, "\n")
	return uuid.NewHash(sha256.New(), writeIDSpace, []byte(name), 4).String()
}

// earlierAttempt is a *CutOffError when an attempt of the step before this one
// may have sent the write and sending it twice could make it twice, an
// *UnreadError when the ledger cannot say, and nil when the write may go out.
func (r *Recorder) earlierAttempt(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, site httpaction.CallSite) error {
	if site.ExecutionKey == "" || site.Attempt < 2 || repeatable(a, params) {
		return nil
	}
	ids := make([]string, 0, site.Attempt-1)
	for attempt := int32(1); attempt < site.Attempt; attempt++ {
		ids = append(ids, writeID(site, m.GetId(), a.GetId(), attempt))
	}
	rows, err := r.store.ListIntegrationWritesByID(ctx, ids)
	if err != nil {
		return &UnreadError{Err: err}
	}
	for _, w := range rows {
		// At most one: the attempt after it sends nothing.
		if w.Status != core.IntegrationWriteFailed || w.Ambiguous {
			return &CutOffError{WentThrough: w.Status == core.IntegrationWriteDone, RanOutOfTime: strings.HasPrefix(w.Error, ranOutOfTime)}
		}
	}
	return nil
}

// repeatable reports whether making the call twice leaves what making it once
// does: a GET, PUT or DELETE, an http/request that carries an idempotency key,
// and the executors that see to it themselves. An executor this does not know
// is not.
func repeatable(a *reliantv1.ActionSpec, params map[string]any) bool {
	method := a.GetRequest().GetMethod()
	switch executor := strings.TrimPrefix(a.GetExecutor(), "go:"); executor {
	case "":
		// http/request, whose method defaults to GET.
		if strings.Contains(method, "{{") {
			if hasIdempotencyKey(params) {
				return true
			}
			if method = paramMethod(params); method == "" {
				method = http.MethodGet
			}
		}
	case "attio.request":
		method = paramMethod(params)
	case linearissue.Executor, "github.pr_merge":
		// The issue's id is the execution's (linearissue.ID); a merge or an
		// auto-merge setting applied twice is applied once.
		return true
	default:
		return false
	}
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

func paramMethod(params map[string]any) string {
	method, _ := params["method"].(string)
	return strings.TrimSpace(method)
}

// hasIdempotencyKey reports whether the request names itself to the service,
// which then takes a second one with the same key for the first. A step's
// attempts all send the same headers.
func hasIdempotencyKey(params map[string]any) bool {
	headers, _ := params["headers"].(map[string]any)
	for name, value := range headers {
		if key, _ := value.(string); strings.EqualFold(name, "Idempotency-Key") && strings.TrimSpace(key) != "" {
			return true
		}
	}
	return false
}

// createIntent records w. An id that is taken means that this very attempt was
// already recorded, so its request may be out: a *CutOffError.
func (r *Recorder) createIntent(ctx context.Context, w *core.IntegrationWrite) error {
	err := r.store.CreateIntegrationWrite(ctx, w)
	if errors.Is(err, core.ErrIntegrationWriteExists) {
		return &CutOffError{}
	}
	if err != nil {
		return fmt.Errorf("record the write: %w", err)
	}
	return nil
}
