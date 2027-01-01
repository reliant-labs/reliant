// Copyright (c) 2026 Reliant Labs
package writeledger

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// A step's write that was cut off after its request may have gone out (its
// time ran out, its worker died, a pause cancelled it) is not sent again by the
// step's next attempt, nor when the step is started again.
//
// The ledger is how that one knows. The id of a step's row is derived from the
// write (CallSite.ExecutionKey), the start and the attempt, so a call finds
// exactly the rows of the ones before it: never those of another iteration, a
// parallel branch or a run started afresh, which are other writes. One the
// provider refused (a rate limit) wrote nothing and does not hold the next one
// back.

// CutOffError is a write that was not sent, because an earlier attempt of the
// same step may have sent it.
type CutOffError struct {
	// WentThrough is true when the provider confirmed the earlier attempt's
	// write, and only its answer was lost.
	WentThrough bool
	// Restarted is true when that was an earlier start of the step: a pause,
	// an interrupt or the end of its retries ended it, and it was started
	// again.
	Restarted bool
	// Forgotten is true when that start is so long ago that the ledger may have
	// deleted what it recorded, so not even whether it sent is known.
	Forgotten bool
	// RanOutOfTime is true when the earlier attempt ended because the step's
	// own time was up.
	RanOutOfTime bool
}

// ranOutOfTime opens the recorded error of a write whose step's time was up
// before the call returned. The next attempt reads it, so changing it would
// make a step retried across a deploy end as though its worker had died.
const ranOutOfTime = "the step ran out of time: "

func (e *CutOffError) Error() string {
	switch {
	case e.WentThrough:
		return "not sent: an earlier attempt of this step already made this write"
	case e.Forgotten:
		return "not sent: this step first started too long ago to know whether it made this write"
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
	parts := []string{site.ExecutionKey, integration, action, strconv.Itoa(int(attempt))}
	// Left out where nothing counts the starts, so that such a call's id stays
	// what it was before they were counted.
	if site.Dispatch >= 1 {
		parts = append(parts, strconv.Itoa(int(site.Dispatch)))
	}
	return uuid.NewHash(sha256.New(), writeIDSpace, []byte(strings.Join(parts, "\n")), 4).String()
}

// issueKeyField associates the stable write with the provider identity chosen
// by its first dispatch. It survives retries and later dispatches.
const issueKeyField = "linear_execution_key"

func (r *Recorder) issueKey(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, site httpaction.CallSite) (string, error) {
	if m.GetId() != "linear" || a.GetId() != "issue.create" {
		return "", nil
	}
	if site.Dispatch < 1 || site.PriorExecutionKey == "" {
		return site.ExecutionKey, nil
	}
	if site.Dispatch == 1 {
		return site.PriorExecutionKey, nil
	}
	if r.now().UTC().Sub(site.FirstDispatch) >= remembered {
		return "", &CutOffError{Restarted: true, Forgotten: true}
	}
	var ids []string
	earlier := site
	for earlier.Dispatch = 1; earlier.Dispatch < site.Dispatch; earlier.Dispatch++ {
		for attempt := int32(1); attempt <= site.DispatchAttempts; attempt++ {
			ids = append(ids, writeID(earlier, m.GetId(), a.GetId(), attempt))
		}
	}
	rows, err := r.store.ListIntegrationWritesByID(ctx, ids)
	if err != nil {
		return "", &UnreadError{Err: err}
	}
	for _, row := range rows {
		if key, _ := row.Correlation[issueKeyField].(string); key != "" {
			return key, nil
		}
	}
	return site.ExecutionKey, nil
}

// earlierAttempt is a *CutOffError when an attempt of the step before this one
// may have sent the write and sending it twice could make it twice, an
// *UnreadError when the ledger cannot say, and nil when the write may go out.
func (r *Recorder) earlierAttempt(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, site httpaction.CallSite) error {
	if site.ExecutionKey == "" || site.Attempt < 2 || repeatable(a, params, true) {
		return nil
	}
	var ids []string
	prior := httpaction.CallSite{ExecutionKey: site.PriorExecutionKey}
	for attempt := int32(1); attempt < site.Attempt; attempt++ {
		ids = append(ids, writeID(site, m.GetId(), a.GetId(), attempt))
		if prior.ExecutionKey != "" {
			ids = append(ids, writeID(prior, m.GetId(), a.GetId(), attempt))
		}
	}
	rows, err := r.store.ListIntegrationWritesByID(ctx, ids)
	if err != nil {
		return &UnreadError{Err: err}
	}
	if cut := possiblySent(rows); cut != nil {
		return cut
	}
	return nil
}

// replacedByRestart is the recorded error of a row taken from an earlier start
// of the step.
const replacedByRestart = "replaced when the step was started again: nothing was sent under this id"

// remembered is how long after the first start of a step the ledger is asked
// what that start sent: a day less than its rows are kept.
const remembered = Retention - 24*time.Hour

// earlierDispatch is earlierAttempt for a step that was started again: a
// *CutOffError when a start before this one may have sent w.
//
// The earlier start may still be running and not have recorded anything yet, so
// reading is not enough. The ids its attempts could use are taken first: an
// attempt cannot send under an id that is taken (createIntent). Each taken row
// is closed as having written nothing, which no reader counts.
func (r *Recorder) earlierDispatch(ctx context.Context, w *core.IntegrationWrite, a *reliantv1.ActionSpec, params map[string]any, site httpaction.CallSite) error {
	if site.ExecutionKey == "" || site.Dispatch < 2 || repeatable(a, params, false) {
		return nil
	}
	at := r.now().UTC()
	if at.Sub(site.FirstDispatch) >= remembered {
		return &CutOffError{Restarted: true, Forgotten: true}
	}
	var ids []string
	earlier := site
	for earlier.Dispatch = 1; earlier.Dispatch < site.Dispatch; earlier.Dispatch++ {
		for attempt := int32(1); attempt <= site.DispatchAttempts; attempt++ {
			taken := *w
			taken.ID = writeID(earlier, w.Integration, w.Action, attempt)
			taken.Status, taken.Error, taken.CompletedAt = core.IntegrationWriteFailed, replacedByRestart, &at
			if err := r.store.CreateIntegrationWrite(ctx, &taken); err != nil && !errors.Is(err, core.ErrIntegrationWriteExists) {
				return &UnreadError{Err: err}
			}
			ids = append(ids, taken.ID)
		}
	}
	rows, err := r.store.ListIntegrationWritesByID(ctx, ids)
	if err != nil {
		return &UnreadError{Err: err}
	}
	// A key makes a second request safe only when it is the one already sent:
	// a step that is started again works its expressions out again.
	if repeatable(a, params, true) {
		rows = slices.DeleteFunc(rows, func(sent *core.IntegrationWrite) bool {
			return sent.Correlation[keyDigestField] == keyDigest(params)
		})
	}
	if cut := possiblySent(rows); cut != nil {
		cut.Restarted = true
		return cut
	}
	return nil
}

// possiblySent is what rows say of a write that may be out, or nil when none of
// them does. A confirmed one counts before one whose outcome is unknown.
func possiblySent(rows []*core.IntegrationWrite) *CutOffError {
	var cut *CutOffError
	// More than one when a request safe to repeat was sent again.
	for _, w := range rows {
		if w.Status == core.IntegrationWriteFailed && !w.Ambiguous {
			continue
		}
		if cut == nil || w.Status == core.IntegrationWriteDone {
			cut = &CutOffError{WentThrough: w.Status == core.IntegrationWriteDone, RanOutOfTime: strings.HasPrefix(w.Error, ranOutOfTime)}
		}
	}
	return cut
}

// repeatable reports whether making the call twice leaves what making it once
// does and notifies nobody twice. The action's manifest says so; one whose
// caller chooses the method goes by that: a GET, PUT or DELETE, or, when byKey,
// an http/request that carries an idempotency key. An action that says nothing
// is not.
func repeatable(a *reliantv1.ActionSpec, params map[string]any, byKey bool) bool {
	if a.Repeatable != nil {
		return a.GetRepeatable()
	}
	method := paramMethod(params)
	switch {
	case strings.Contains(a.GetRequest().GetMethod(), "{{"):
		// http/request, whose method defaults to GET.
		if method == "" || (byKey && idempotencyKey(params) != "") {
			return true
		}
	case a.GetExecutor() == "go:attio.request":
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

// idempotencyKey is the key by which the request names itself to the service,
// which then takes a second one with the same key for the first, or "". A
// step's attempts all send the same headers.
func idempotencyKey(params map[string]any) string {
	headers, _ := params["headers"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		if key, _ := headers[name].(string); strings.EqualFold(name, "Idempotency-Key") && strings.TrimSpace(key) != "" {
			return key
		}
	}
	return ""
}

// keyDigestField is where a row's correlation keeps keyDigest. No event carries
// it, so nothing matches on it.
const keyDigestField = "idempotency_key_sha256"

// keyDigest is the digest of the request's idempotency key, "" without one.
func keyDigest(params map[string]any) string {
	key := idempotencyKey(params)
	if key == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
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
