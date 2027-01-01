// Copyright (c) 2026 Reliant Labs
package writeledger_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

// The release before writes had names looks for what an earlier attempt sent
// under these ids, so they must stay what they are.
func TestTheIDsOfAttemptsStayWhatTheyWere(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.dispatch = 1
	_, err := a.call(t.Context(), nil, "write", 1)
	require.NoError(t, err)

	rows, err := a.ledger.ListIntegrationWritesByID(t.Context(), []string{"9f030133-4ac1-42f4-97e2-69381f7c29ac"})

	require.NoError(t, err)
	require.Len(t, rows, 1, "the row of write/start-1, http/request, attempt 1")
	assert.Equal(t, core.IntegrationWriteDone, rows[0].Status)
}

// firstStart calls attempt of the write's first start, as a worker that names
// writes does or as one that does not.
func (a *attempts) firstStart(store writeledger.Store, named bool, attempt int32) (*httpaction.Result, error) {
	a.t.Helper()
	if named {
		a.dispatch = 1
		return a.call(a.t.Context(), store, "write", attempt)
	}
	a.dispatch = 0
	return a.call(a.t.Context(), store, execution("write", 1), attempt)
}

// In a rolling deploy or a rollback one attempt of a start runs on a worker
// that names writes, and the next on one that does not. Whichever sent, the
// other finds it.
func TestWorkersOfTwoReleasesFindEachOthersAttempts(t *testing.T) {
	t.Parallel()
	for name, named := range map[string]bool{"the named one sent": true, "the unnamed one sent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			_, err := a.firstStart(unsettled{a.ledger}, named, 1)
			require.NoError(t, err)

			_, err = a.firstStart(nil, !named, 2)

			var cut *writeledger.CutOffError
			require.ErrorAs(t, err, &cut)
			assert.Equal(t, &writeledger.CutOffError{}, cut)
			assert.Equal(t, 1, a.runner.calls)
		})
		t.Run(name+" and was refused", func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			a.runner.result = &httpaction.Result{IsError: true, Retryable: true, StatusCode: 429}
			_, err := a.firstStart(nil, named, 1)
			require.NoError(t, err)

			_, err = a.firstStart(nil, !named, 2)

			require.NoError(t, err)
			assert.Equal(t, 2, a.runner.calls)
		})
	}
}

// The start is found from its name even when the attempt that sent ran on a
// worker that does not name writes.
func TestTheNextStartFindsAnAttemptOfTheReleaseBefore(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	_, err := a.firstStart(&dyingAfter{Ledger: a.ledger, rows: 1}, true, 1)
	require.NoError(t, err)
	_, err = a.firstStart(unsettled{a.ledger}, false, 2)
	require.NoError(t, err)
	require.Equal(t, 1, a.runner.calls)

	a.dispatch = 2
	_, err = a.call(t.Context(), nil, "write", 1)

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, &writeledger.CutOffError{Restarted: true}, cut)
	assert.Equal(t, 1, a.runner.calls)
}

// Also when the step was started again before: a worker that does not name
// writes takes over a later start, and the start after that one finds it.
func TestALaterStartIsSharedWithTheReleaseBeforeToo(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.runner.result = &httpaction.Result{IsError: true, StatusCode: 422}
	_, err := a.firstStart(nil, true, 1)
	require.NoError(t, err)
	a.dispatch = 2
	_, err = a.call(t.Context(), unsettled{a.ledger}, "write", 1)
	require.NoError(t, err)
	require.Equal(t, 2, a.runner.calls)

	var cut *writeledger.CutOffError
	a.dispatch = 0
	_, err = a.call(t.Context(), nil, execution("write", 2), 2)
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, &writeledger.CutOffError{}, cut)
	a.dispatch = 3
	_, err = a.call(t.Context(), nil, "write", 1)
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, &writeledger.CutOffError{Restarted: true}, cut)
	assert.Equal(t, 2, a.runner.calls)
}

// dyingAfter is a ledger whose worker dies once it has tried to record rows.
type dyingAfter struct {
	*writeledger.Ledger
	rows int
}

func (d *dyingAfter) CreateIntegrationWrite(ctx context.Context, w *core.IntegrationWrite) error {
	if d.rows == 0 {
		return errors.New("the worker died")
	}
	d.rows--
	return d.Ledger.CreateIntegrationWrite(ctx, w)
}

// A worker that dies after the start's row and before the attempt's has sent
// nothing: whoever comes next sends.
func TestAWorkerLostBetweenTheTwoRowsHasSentNothing(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]func(a *attempts) error{
		"the next attempt": func(a *attempts) error {
			_, err := a.firstStart(nil, true, 2)
			return err
		},
		"the next attempt, by the release before": func(a *attempts) error {
			_, err := a.firstStart(nil, false, 2)
			return err
		},
		"the next start": func(a *attempts) error {
			a.dispatch = 2
			_, err := a.call(a.t.Context(), nil, "write", 1)
			return err
		},
		"a start after one that never looked": func(a *attempts) error {
			a.dispatch = 3
			_, err := a.call(a.t.Context(), nil, "write", 1)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			res, err := a.firstStart(&dyingAfter{Ledger: a.ledger, rows: 1}, true, 1)
			require.NoError(t, err)
			require.True(t, res.IsError)
			require.Zero(t, a.runner.calls)

			require.NoError(t, next(a))

			assert.Equal(t, 1, a.runner.calls)
			_, err = a.firstStart(nil, true, 3)
			var cut *writeledger.CutOffError
			require.ErrorAs(t, err, &cut, "the lost start was still able to send")
			assert.Equal(t, 1, a.runner.calls)
		})
	}
}

// A start that dies while it closes the ones before it has sent nothing, and
// its next attempt still finds what the first start sent.
func TestAStartLostWhileItLooksIsMadeAgain(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	_, err := a.firstStart(unsettled{a.ledger}, true, 5)
	require.NoError(t, err)
	a.dispatch = 2
	for rows := range 4 {
		_, err = a.call(t.Context(), &dyingAfter{Ledger: a.ledger, rows: rows}, "write", 1)
		var unread *writeledger.UnreadError
		require.ErrorAs(t, err, &unread, "after %d rows", rows)
	}

	_, err = a.call(t.Context(), nil, "write", 2)

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, &writeledger.CutOffError{Restarted: true}, cut)
	assert.Equal(t, 1, a.runner.calls)
}

// A start leaves one row more for a write that is not safe to repeat, and none
// for one that is.
func TestOnlyAWriteThatIsHeldBackRecordsItsStarts(t *testing.T) {
	t.Parallel()
	for method, want := range map[string]int{"POST": 2, "PUT": 1} {
		params := posting()
		params["method"] = method
		a := newAttempts(t, post, params)
		counted := &dyingAfter{Ledger: a.ledger, rows: 10}
		_, err := a.firstStart(counted, true, 1)
		require.NoError(t, err)
		assert.Equal(t, want, 10-counted.rows, method)
	}
}

// linearStart makes attempt of a start of a step that creates a Linear issue,
// as a worker that names writes does or as one that does not.
func (a *attempts) linearStart(store writeledger.Store, named bool, start, attempt int32) (*httpaction.Result, error) {
	a.t.Helper()
	a.uses, a.params = "linear/issue.create@1", map[string]any{"team_id": "9cfb482a-81e3-4154-b5b9-2c805e70a02d", "title": "Checkout times out"}
	if named {
		a.dispatch = start
		return a.call(a.t.Context(), store, "write", attempt)
	}
	a.dispatch = 0
	return a.call(a.t.Context(), store, execution("write", start), attempt)
}

// A later start goes on with the issue of the first one, which a worker that
// does not name writes cannot find: it would make another under the start's own
// key. Wherever the later start's worker is lost, the other one sends only when
// that start has neither asked for the issue nor taken the other's id, and no
// attempt after it makes one more.
func TestTheReleaseBeforeMakesNoSecondIssueForALaterStart(t *testing.T) {
	t.Parallel()
	first, second := execution("write", 1), execution("write", 2)
	// The first start's row and its five ids, then the ids of this start's own
	// attempts 1 and 2; after all five its row and that of the attempt.
	const secondIDTaken, all = 1 + 5 + 2, 1 + 5 + 5 + 2
	for rows := range all + 1 {
		t.Run(fmt.Sprintf("lost after %d rows", rows), func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			_, err := a.linearStart(nil, true, 1, 1)
			require.NoError(t, err)
			want := []string{first}
			_, _ = a.linearStart(&dyingAfter{Ledger: a.ledger, rows: rows}, true, 2, 1)
			if rows == all {
				want = append(want, first)
			}
			require.Equal(t, want, a.runner.keys)

			_, err = a.linearStart(nil, false, 2, 2)

			next := first
			if rows < secondIDTaken {
				require.NoError(t, err)
				next = second
				want = append(want, second)
			} else {
				var cut *writeledger.CutOffError
				require.ErrorAs(t, err, &cut)
			}
			require.Equal(t, want, a.runner.keys)
			_, err = a.linearStart(nil, true, 2, 3)
			require.NoError(t, err)
			_, err = a.linearStart(nil, true, 3, 1)
			require.NoError(t, err)
			assert.Equal(t, append(want, next, first), a.runner.keys)
		})
	}
}

// overtaken is a ledger where something happens just before the first row is
// recorded.
type overtaken struct {
	*writeledger.Ledger
	once   sync.Once
	before func()
}

func (o *overtaken) CreateIntegrationWrite(ctx context.Context, w *core.IntegrationWrite) error {
	o.once.Do(o.before)
	return o.Ledger.CreateIntegrationWrite(ctx, w)
}

// An attempt of the release before that is still running may send after the
// next one has looked. That one then sees it when it takes the ids, and does
// not ask for the first start's issue as if nothing had been made since.
func TestALaterStartOvertakenByTheReleaseBeforeSendsNothing(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	_, err := a.linearStart(nil, true, 1, 1)
	require.NoError(t, err)
	store := &overtaken{Ledger: a.ledger, before: func() {
		older := *a
		_, err := older.linearStart(unsettled{a.ledger}, false, 2, 1)
		assert.NoError(t, err)
	}}

	_, err = a.linearStart(store, true, 2, 2)

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, &writeledger.CutOffError{}, cut)
	assert.Equal(t, []string{execution("write", 1), execution("write", 2)}, a.runner.keys)
}

// A later start that finds no issue to go on with keeps the ids that a worker
// of the release before looks for.
func TestALaterStartWithAnIssueOfItsOwnIsSharedWithTheReleaseBefore(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.runner.result = &httpaction.Result{IsError: true, StatusCode: 422}
	_, err := a.linearStart(nil, true, 1, 1)
	require.NoError(t, err)
	_, err = a.linearStart(unsettled{a.ledger}, true, 2, 1)
	require.NoError(t, err)

	_, err = a.linearStart(nil, false, 2, 2)

	require.NoError(t, err)
	assert.Equal(t, []string{execution("write", 1), execution("write", 2), execution("write", 2)}, a.runner.keys)
}
