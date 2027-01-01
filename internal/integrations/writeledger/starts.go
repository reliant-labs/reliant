// Copyright (c) 2026 Reliant Labs
package writeledger

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// A step's write is made by one or more starts of the step, each an execution
// with attempts of its own (cutoff.go). A start is a row whose id is derived
// from the write's name (CallSite.WriteKey) and the start's number. It names
// the execution, which is how a later start finds what its attempts sent.
//
// The order is what makes this safe: the start's row, then the attempt's row,
// then the request. A worker lost between the first two sent nothing, and both
// its next attempt and the next start see that. The start before may also still
// be running when the next one looks, so reading is not enough: the next one
// first takes the ids the other could still use, and whoever writes an id first
// has it. A start without a row can then no longer get one, and one with a row
// can no longer record an attempt, so neither can send.
//
// A start that makes its object under the key of one before it does the same to
// itself: a worker that does not name writes would make a second object under
// this execution's own key. So the start takes the ids such a worker would use
// before it has a row, and its attempts are recorded under others (attemptID).
//
// All these rows are closed as having written nothing, which no reader counts.

// writeStart is what a start's row says. The zero one is a start that a later
// one closed before it had a row.
type writeStart struct {
	// execution is its CallSite.ExecutionKey.
	execution string
	// object is the key it makes its object under (chosenID), its own or that
	// of a start before it.
	object string
}

// The fields of a start's correlation. No event carries them.
const (
	startExecutionField = "execution_key"
	startObjectField    = "object_key"
)

// The recorded errors of a start's row and of an id taken from an earlier start.
const (
	startedHere       = "names an execution of the step: nothing was sent under this id"
	replacedByRestart = "replaced when the step was started again: nothing was sent under this id"
	goesOnWithEarlier = "goes on with the object of an earlier start of the step: nothing was sent under this id"
)

// remembered is how long after the first start of a step the ledger is asked
// what that start sent: a day less than its rows are kept.
const remembered = Retention - 24*time.Hour

// chosenID reports whether the action creates an object whose id it derives
// from its execution's key, so that asking again under that key finds it.
func chosenID(w *core.IntegrationWrite) bool {
	return w.Integration == "linear" && w.Action == "issue.create"
}

// start records this start of w's step and returns the key its object is made
// under. It is a *CutOffError when a start before this one may have sent w, or
// when a later one has taken over, and an *UnreadError when the ledger cannot
// say. w needs no more than what it is and whom it belongs to.
func (r *Recorder) start(ctx context.Context, w *core.IntegrationWrite, a *reliantv1.ActionSpec, params map[string]any, site httpaction.CallSite) (object string, err error) {
	if site.ExecutionKey == "" || site.WriteKey == "" || site.Dispatch < 1 || (repeatable(a, params, false) && !chosenID(w)) {
		return site.ExecutionKey, nil
	}
	own := writeStart{execution: site.ExecutionKey, object: site.ExecutionKey}
	if site.Dispatch > 1 {
		// One with a row has looked at the starts before it, and closed them.
		recorded, err := r.readStart(ctx, startID(w, site, site.Dispatch))
		if err != nil {
			return "", err
		}
		if recorded == nil {
			own.object, err = r.earlierStarts(ctx, w, a, params, site)
			if err != nil {
				return "", err
			}
		}
	}
	recorded, err := r.recordStart(ctx, w, startID(w, site, site.Dispatch), own)
	if err != nil {
		return "", err
	}
	if recorded.execution != site.ExecutionKey {
		return "", &CutOffError{}
	}
	return recorded.object, nil
}

// earlierStarts closes the starts of w before this one. It is a *CutOffError
// when one of them may have sent w, and otherwise returns the key for w's
// object: that of the start which may have made one, else this execution's.
func (r *Recorder) earlierStarts(ctx context.Context, w *core.IntegrationWrite, a *reliantv1.ActionSpec, params map[string]any, site httpaction.CallSite) (object string, err error) {
	if r.now().UTC().Sub(site.FirstDispatch) >= remembered {
		return "", &CutOffError{Restarted: true, Forgotten: true}
	}
	if chosenID(w) && site.Attempt > 1 {
		// This execution has no row although it is not its first attempt: a
		// worker that does not name writes may have made the object before.
		rows, err := r.attemptsBefore(ctx, w.Integration, w.Action, site)
		if err != nil {
			return "", err
		}
		if possiblySent(rows) != nil {
			return site.ExecutionKey, nil
		}
	}
	// All of them are closed before anything is decided.
	var sent []*core.IntegrationWrite
	object = site.ExecutionKey
	for dispatch := int32(1); dispatch < site.Dispatch; dispatch++ {
		before, err := r.recordStart(ctx, w, startID(w, site, dispatch), writeStart{})
		if err != nil {
			return "", unread(err)
		}
		if before.execution == "" {
			continue
		}
		rows, err := r.takeAttempts(ctx, w, before, site.DispatchAttempts, replacedByRestart)
		if err != nil {
			return "", unread(err)
		}
		if object == site.ExecutionKey && possiblySent(rows) != nil {
			object = before.object
		}
		sent = append(sent, rows...)
	}
	if chosenID(w) {
		if object == site.ExecutionKey {
			return object, nil
		}
		rows, err := r.takeAttempts(ctx, w, writeStart{execution: site.ExecutionKey, object: site.ExecutionKey}, site.DispatchAttempts, goesOnWithEarlier)
		if err != nil {
			return "", unread(err)
		}
		// An attempt before this one was still running and came first.
		if cut := possiblySent(rows); cut != nil {
			return "", cut
		}
		return object, nil
	}
	// A key makes a second request safe only when it is the one already sent:
	// a step that is started again works its expressions out again.
	if repeatable(a, params, true) {
		sent = slices.DeleteFunc(sent, func(w *core.IntegrationWrite) bool {
			return w.Correlation[keyDigestField] == keyDigest(params)
		})
	}
	if cut := possiblySent(sent); cut != nil {
		cut.Restarted = true
		return "", cut
	}
	return site.ExecutionKey, nil
}

// unread is err as an *UnreadError.
func unread(err error) error {
	var already *UnreadError
	if errors.As(err, &already) {
		return err
	}
	return &UnreadError{Err: err}
}

// attemptID is the id of the row for one attempt of start s: the one a worker
// that does not name writes looks for, unless s has taken those.
func attemptID(w *core.IntegrationWrite, s writeStart, attempt int32) string {
	if s.object == s.execution {
		return writeID(s.execution, w.Integration, w.Action, attempt)
	}
	return rowID("object", s.execution, w.Integration, w.Action, strconv.Itoa(int(attempt)))
}

// takeAttempts takes the ids the attempts of s have not used, and returns the
// rows under all of them.
func (r *Recorder) takeAttempts(ctx context.Context, w *core.IntegrationWrite, s writeStart, attempts int32, reason string) ([]*core.IntegrationWrite, error) {
	ids := make([]string, 0, attempts)
	for attempt := int32(1); attempt <= attempts; attempt++ {
		id := attemptID(w, s, attempt)
		if _, err := r.createClosed(ctx, w, id, reason, nil); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return r.store.ListIntegrationWritesByID(ctx, ids)
}

func startID(w *core.IntegrationWrite, site httpaction.CallSite, dispatch int32) string {
	return rowID("start", site.WriteKey, w.Integration, w.Action, strconv.Itoa(int(dispatch)))
}

// recordStart writes s under id, or returns what is there already.
func (r *Recorder) recordStart(ctx context.Context, w *core.IntegrationWrite, id string, s writeStart) (writeStart, error) {
	reason := replacedByRestart
	if s.execution != "" {
		reason = startedHere
	}
	created, err := r.createClosed(ctx, w, id, reason, map[string]any{startExecutionField: s.execution, startObjectField: s.object})
	if err != nil || created {
		return s, err
	}
	recorded, err := r.readStart(ctx, id)
	if err != nil {
		return writeStart{}, err
	}
	if recorded == nil {
		return writeStart{}, &UnreadError{Err: errors.New("the row of a start is gone")}
	}
	return *recorded, nil
}

// readStart is the start recorded under id, or nil.
func (r *Recorder) readStart(ctx context.Context, id string) (*writeStart, error) {
	rows, err := r.store.ListIntegrationWritesByID(ctx, []string{id})
	if err != nil {
		return nil, &UnreadError{Err: err}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	execution, _ := rows[0].Correlation[startExecutionField].(string)
	object, _ := rows[0].Correlation[startObjectField].(string)
	return &writeStart{execution: execution, object: object}, nil
}

// createClosed records a row that says nothing was written, as belonging to
// whom w belongs to, and reports false when the id is taken.
func (r *Recorder) createClosed(ctx context.Context, w *core.IntegrationWrite, id, reason string, correlation map[string]any) (bool, error) {
	at := r.now().UTC()
	row := *w
	row.ID, row.Correlation = id, correlation
	row.Status, row.Error, row.CompletedAt = core.IntegrationWriteFailed, reason, &at
	err := r.store.CreateIntegrationWrite(ctx, &row)
	if errors.Is(err, core.ErrIntegrationWriteExists) {
		return false, nil
	}
	return err == nil, err
}
