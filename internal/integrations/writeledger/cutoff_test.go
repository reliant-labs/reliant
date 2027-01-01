// Copyright (c) 2026 Reliant Labs
package writeledger_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

// attempts makes one step's calls, attempt by attempt, against a ledger.
type attempts struct {
	t      *testing.T
	ledger *writeledger.Ledger
	runner *fakeRunner
	uses   string
	params map[string]any
	// dispatch is which start of the step the calls are, 0 where nothing counts
	// them. The first was made at first, and it is now.
	dispatch   int32
	first, now time.Time
}

func newAttempts(t *testing.T, uses string, params map[string]any) *attempts {
	now := time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
	return &attempts{t: t, ledger: ledgerOf(db.NewTestRepo(t)), uses: uses, params: params, first: now, now: now,
		runner: &fakeRunner{result: &httpaction.Result{StatusCode: 200, Data: map[string]any{}}}}
}

// call makes attempt of execution key over store (nil: the ledger). With a
// dispatch, key is the write's name and each start an execution of its own.
func (a *attempts) call(ctx context.Context, store writeledger.Store, key string, attempt int32) (*httpaction.Result, error) {
	a.t.Helper()
	if store == nil {
		store = a.ledger
	}
	write := ""
	if a.dispatch > 0 {
		write, key = key, execution(key, a.dispatch)
	}
	action, err := catalog.MustBuiltin().ResolveStep(a.uses)
	require.NoError(a.t, err)
	return writeledger.New(writeledger.Deps{Store: store, Runs: nil, Workflows: nil, PRLinks: nil, Now: func() time.Time { return a.now }}).Wrap(a.runner).RunAuthenticated(ctx, action.Manifest, action.Spec, a.params, nil,
		httpaction.CallSite{RunID: "run", NodeID: "send", ToolCallID: "one-step-id", ExecutionKey: key, Attempt: attempt,
			WriteKey: write, Dispatch: a.dispatch, DispatchAttempts: 5, FirstDispatch: a.first})
}

// execution is what the nth start of the step is called as an execution.
func execution(write string, start int32) string { return fmt.Sprintf("%s/start-%d", write, start) }

// unsettled is a ledger whose worker dies before it settles a row.
type unsettled struct{ *writeledger.Ledger }

func (unsettled) CompleteIntegrationWrite(context.Context, string, core.IntegrationWriteResult) (bool, error) {
	return false, nil
}

// outOfTime is a context whose deadline passes when done closes.
type outOfTime struct {
	context.Context
	done chan struct{}
}

func (c outOfTime) Done() <-chan struct{} { return c.done }
func (c outOfTime) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

const post = "http/request@1"

func posting() map[string]any {
	return map[string]any{"url": "https://api.example.com/orders", "method": "POST"}
}

// What the attempt before left in the ledger decides whether a write goes out.
func TestAnAttemptDoesNotSendWhatTheOneBeforeMayHaveSent(t *testing.T) {
	t.Parallel()
	refused := &httpaction.Result{IsError: true, Retryable: true, StatusCode: 429}
	for name, tc := range map[string]struct {
		first *httpaction.Result
		// lost: the first attempt's worker dies before it settles the row.
		lost, outOfTime bool
		// want is nil when the second attempt sends.
		want *writeledger.CutOffError
	}{
		"its worker died":                       {lost: true, want: &writeledger.CutOffError{}},
		"its time ran out":                      {first: &httpaction.Result{IsError: true}, outOfTime: true, want: &writeledger.CutOffError{RanOutOfTime: true}},
		"it got no answer":                      {first: &httpaction.Result{IsError: true}, want: &writeledger.CutOffError{}},
		"it got a server error":                 {first: &httpaction.Result{IsError: true, StatusCode: 502}, want: &writeledger.CutOffError{}},
		"it went through":                       {want: &writeledger.CutOffError{WentThrough: true}},
		"it went through as its time ran out":   {outOfTime: true, want: &writeledger.CutOffError{WentThrough: true}},
		"it was refused for a rate limit":       {first: refused},
		"it was refused as its time was all up": {first: refused, outOfTime: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			if tc.first != nil {
				a.runner.result = tc.first
			}
			ctx := t.Context()
			if tc.outOfTime {
				timed := outOfTime{Context: ctx, done: make(chan struct{})}
				ctx = timed
				a.runner.onCall = func() { close(timed.done) }
			}
			var store writeledger.Store
			if tc.lost {
				store = unsettled{a.ledger}
			}
			_, err := a.call(ctx, store, "execution", 1)
			require.NoError(t, err)
			require.Equal(t, 1, a.runner.calls)
			a.runner.onCall = nil

			_, err = a.call(t.Context(), nil, "execution", 2)

			if tc.want == nil {
				require.NoError(t, err)
				assert.Equal(t, 2, a.runner.calls)
				return
			}
			var cut *writeledger.CutOffError
			require.ErrorAs(t, err, &cut)
			assert.Equal(t, tc.want, cut)
			assert.Equal(t, 1, a.runner.calls)
		})
	}
}

// Every earlier attempt counts, not only the last: a rate limit in between
// does not hide a send before it.
func TestAnAttemptLooksAtEveryAttemptBefore(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.runner.result = &httpaction.Result{IsError: true, StatusCode: 429}
	_, err := a.call(t.Context(), nil, "execution", 1)
	require.NoError(t, err)
	_, err = a.call(t.Context(), unsettled{a.ledger}, "execution", 2)
	require.NoError(t, err)

	_, err = a.call(t.Context(), nil, "execution", 4) // attempt 3 never reached its call

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, 2, a.runner.calls)
}

// Another execution of the same step sends, whatever the first one left: a
// parallel branch, another iteration, and a run started afresh under the same
// id.
func TestAnotherExecutionOfTheStepSends(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	_, err := a.call(t.Context(), unsettled{a.ledger}, "position/run-1/5", 1)
	require.NoError(t, err)

	for i, key := range []string{"position/run-1/6", "position/run-2/5"} {
		_, err := a.call(t.Context(), nil, key, 2) // its attempt 1 never reached its call
		require.NoError(t, err)
		assert.Equal(t, 2+i, a.runner.calls, key)
	}
}

// An attempt that is already recorded may have sent, so it does not send
// again and is no database error.
func TestAnAttemptAlreadyRecordedDoesNotSend(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	_, err := a.call(t.Context(), unsettled{a.ledger}, "execution", 1)
	require.NoError(t, err)

	_, err = a.call(t.Context(), nil, "execution", 1)

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, 1, a.runner.calls)
}

// Two writes of one attempt are two rows, and neither holds the other back. A
// call no step execution makes has no attempts.
func TestWritesThatShareAnExecutionAreRecordedApart(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, "slack/message.post@1", map[string]any{"channel": "C1", "text": "hi"})
	_, err := a.call(t.Context(), nil, "execution", 1)
	require.NoError(t, err)
	a.uses = "slack/reaction.add@1"
	_, err = a.call(t.Context(), nil, "execution", 1)
	require.NoError(t, err)

	for range 2 {
		_, err = a.call(t.Context(), nil, "", 0)
		require.NoError(t, err)
	}
	assert.Equal(t, 4, a.runner.calls)
}

// A ledger that cannot be read sends nothing.
func TestALedgerThatCannotBeReadSendsNothing(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())

	_, err := a.call(t.Context(), brokenStore{}, "execution", 2)

	var unread *writeledger.UnreadError
	require.ErrorAs(t, err, &unread)
	assert.Zero(t, a.runner.calls)
}

// What an earlier start of the step left in the ledger decides whether the next
// one sends.
func TestAStepStartedAgainDoesNotSendWhatItMayHaveSent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		first *httpaction.Result
		// lost: the first dispatch has not settled its row.
		lost bool
		// want is nil when the next dispatch sends.
		want *writeledger.CutOffError
	}{
		"it has not settled":              {lost: true, want: &writeledger.CutOffError{Restarted: true}},
		"it got no answer":                {first: &httpaction.Result{IsError: true}, want: &writeledger.CutOffError{Restarted: true}},
		"it got a server error":           {first: &httpaction.Result{IsError: true, StatusCode: 502}, want: &writeledger.CutOffError{Restarted: true}},
		"it went through":                 {want: &writeledger.CutOffError{Restarted: true, WentThrough: true}},
		"it was refused for a rate limit": {first: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 429}},
		"it was refused":                  {first: &httpaction.Result{IsError: true, StatusCode: 422}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			if tc.first != nil {
				a.runner.result = tc.first
			}
			var store writeledger.Store
			if tc.lost {
				store = unsettled{a.ledger}
			}
			a.dispatch = 1
			_, err := a.call(t.Context(), store, "write", 1)
			require.NoError(t, err)

			a.dispatch = 2
			_, err = a.call(t.Context(), nil, "write", 1)

			if tc.want == nil {
				require.NoError(t, err)
				assert.Equal(t, 2, a.runner.calls)
				return
			}
			var cut *writeledger.CutOffError
			require.ErrorAs(t, err, &cut)
			assert.Equal(t, tc.want, cut)
			assert.Equal(t, 1, a.runner.calls)
		})
	}
}

// Every earlier dispatch and every attempt of each counts, also across one
// that never reached its call.
func TestADispatchLooksAtEveryDispatchBefore(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.dispatch = 1
	_, err := a.call(t.Context(), unsettled{a.ledger}, "write", 3)
	require.NoError(t, err)

	a.dispatch = 3
	_, err = a.call(t.Context(), nil, "write", 1)

	var cut *writeledger.CutOffError
	require.ErrorAs(t, err, &cut)
	assert.Equal(t, 1, a.runner.calls)
}

// The cancelled dispatch may not have recorded anything when the next one
// looks. It finds its ids taken and sends nothing.
func TestACancelledDispatchThatComesLateSendsNothing(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.dispatch = 2
	_, err := a.call(t.Context(), nil, "write", 1)
	require.NoError(t, err)

	a.dispatch = 1
	for _, attempt := range []int32{1, 5} {
		_, err = a.call(t.Context(), nil, "write", attempt)
		var cut *writeledger.CutOffError
		require.ErrorAs(t, err, &cut, "attempt %d", attempt)
	}
	assert.Equal(t, 1, a.runner.calls)
}

// However the two dispatches overlap, one of them sends.
func TestOfACancelledDispatchAndTheNextOneExactlyOneSends(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	for i := range 10 {
		key := fmt.Sprintf("write-%d", i)
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for n := range errs {
			dispatch := *a
			dispatch.dispatch = int32(n + 1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[n] = dispatch.call(context.Background(), nil, key, 1)
			}()
		}
		close(start)
		wg.Wait()

		assert.Equal(t, i+1, a.runner.calls, key)
		assert.True(t, (errs[0] == nil) != (errs[1] == nil), "%s: %v", key, errs)
	}
}

// A request with an idempotency key is sent again only under the key already
// sent; a PUT whatever its key says.
func TestAChangedIdempotencyKeyMakesNothingSafeToRepeat(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		method, first, second string
		sends                 bool
	}{
		"a POST under the same key":   {method: "POST", first: "order-42", second: "order-42", sends: true},
		"a POST under another key":    {method: "POST", first: "order-42", second: "order-43"},
		"a POST that had no key yet":  {method: "POST", second: "order-42"},
		"a POST that has no key left": {method: "POST", first: "order-42"},
		"a PUT under another key":     {method: "PUT", first: "order-42", second: "order-43", sends: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			under := func(key string) map[string]any {
				params := posting()
				params["method"] = tc.method
				params["headers"] = map[string]any{"Idempotency-Key": key}
				return params
			}
			a := newAttempts(t, post, under(tc.first))
			a.dispatch = 1
			_, err := a.call(t.Context(), unsettled{a.ledger}, "write", 1)
			require.NoError(t, err)

			a.dispatch, a.params = 2, under(tc.second)
			_, err = a.call(t.Context(), nil, "write", 1)

			assert.Equal(t, tc.sends, err == nil, "%v", err)
			assert.Equal(t, tc.sends, a.runner.calls == 2)
		})
	}
}

// The ledger keeps a row for 30 days. A step paused for longer finds nothing,
// which does not mean that nothing was sent.
func TestAStepStartedAgainAfterItsRowIsGoneSendsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		paused    time.Duration
		forgotten bool
	}{
		"while the row is kept":  {paused: 28 * 24 * time.Hour},
		"when it is about to go": {paused: writeledger.Retention - time.Hour, forgotten: true},
		"after it was pruned":    {paused: writeledger.Retention + 24*time.Hour, forgotten: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAttempts(t, post, posting())
			a.dispatch = 1
			_, err := a.call(t.Context(), unsettled{a.ledger}, "write", 1)
			require.NoError(t, err)

			a.now, a.dispatch = a.first.Add(tc.paused), 2
			_, err = writeledger.New(writeledger.Deps{Store: a.ledger, Runs: nil, Workflows: nil, PRLinks: nil, Now: func() time.Time { return a.now }}).Prune(t.Context(), a.ledger)
			require.NoError(t, err)
			_, err = a.call(t.Context(), nil, "write", 1)

			var cut *writeledger.CutOffError
			require.ErrorAs(t, err, &cut)
			assert.Equal(t, &writeledger.CutOffError{Restarted: true, Forgotten: tc.forgotten}, cut)
			assert.Equal(t, 1, a.runner.calls)
		})
	}
}

// A dispatch that cannot take or read the earlier rows sends nothing.
func TestADispatchThatCannotReadTheLedgerSendsNothing(t *testing.T) {
	t.Parallel()
	a := newAttempts(t, post, posting())
	a.dispatch = 2

	_, err := a.call(t.Context(), brokenStore{}, "write", 1)

	var unread *writeledger.UnreadError
	require.ErrorAs(t, err, &unread)
	assert.Zero(t, a.runner.calls)
}

// Every writing action of the catalog says in its manifest whether sending it
// twice leaves what sending it once does, and the ledger goes by that. An
// action added here is one that notifies nobody twice either.
func TestWhichWritesAreHeldBack(t *testing.T) {
	t.Parallel()
	sentAgain := map[string]bool{
		"github/content.put": true, "github/issue.comment.update": true, "github/issue.labels.add": true,
		"github/issue.labels.remove": true, "github/issue.update": true, "github/labels.create": true,
		"github/pr.merge": true, "github/pr.update": true,
		"google_calendar/event.delete": true, "google_sheets/values.clear": true, "google_sheets/values.update": true,
		"linear/issue.create": true, "linear/issue.update": true, "sentry/issue.update": true,
		"slack/message.update": true, "slack/reaction.add": true,
	}
	byMethod := map[string]bool{"http/request": true, "attio/request": true}
	seen := map[string]bool{}
	for _, m := range catalog.MustBuiltin().Manifests() {
		for _, a := range m.GetActions() {
			name := m.GetId() + "/" + a.GetId()
			// An action an MCP server provides is an agent's tool, never a step.
			if !a.GetMutates() || a.GetExecutor() == manifest.McpExecutor || byMethod[name] {
				assert.Nil(t, a.Repeatable, "%s declares repeatable, which nothing reads", name)
				continue
			}
			if assert.NotNil(t, a.Repeatable, "%s writes: declare repeatable in its manifest (ActionSpec.repeatable), false when in doubt", name) {
				assert.Equal(t, sentAgain[name], a.GetRepeatable(), name)
			}
			assert.Equal(t, sentAgain[name], sendsAgain(t, m, a, map[string]any{}), name)
			seen[name] = true
		}
	}
	for name := range sentAgain {
		assert.True(t, seen[name], "%s is not a writing action", name)
	}
	for method, again := range map[string]bool{"GET": true, "PUT": true, "DELETE": true, "POST": false, "PATCH": false, "post": false} {
		for name := range byMethod {
			action, err := catalog.MustBuiltin().ResolveStep(name + "@1")
			require.NoError(t, err)
			assert.Equal(t, again, sendsAgain(t, action.Manifest, action.Spec, map[string]any{"method": method}), "%s %s", name, method)
		}
	}
	unset, err := catalog.MustBuiltin().ResolveStep(post)
	require.NoError(t, err)
	assert.True(t, sendsAgain(t, unset.Manifest, unset.Spec, map[string]any{}), "a request without a method is a GET")
}

// A POST that carries an idempotency key is sent again: the service takes the
// second for the first. An empty key names nothing.
func TestARequestWithAnIdempotencyKeyIsSentAgain(t *testing.T) {
	t.Parallel()
	action, err := catalog.MustBuiltin().ResolveStep(post)
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		headers map[string]any
		again   bool
	}{
		"a key":               {headers: map[string]any{"Idempotency-Key": "order-42"}, again: true},
		"a key in lower case": {headers: map[string]any{"idempotency-key": "order-42"}, again: true},
		"an empty key":        {headers: map[string]any{"Idempotency-Key": " "}},
		"another header":      {headers: map[string]any{"X-Request-Id": "order-42"}},
	} {
		params := posting()
		params["headers"] = tc.headers
		assert.Equal(t, tc.again, sendsAgain(t, action.Manifest, action.Spec, params), name)
	}
}

// sendsAgain reports whether a second attempt calls the action after a first
// that may have.
func sendsAgain(t *testing.T, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any) bool {
	t.Helper()
	params["issue_id"] = "5b0c5c5e-7f0e-4f0e-9d0e-2f6f2f0f0f0f" // a UUID, so Linear reads nothing first
	store := &writeledger.MockStore{
		CreateIntegrationWriteFunc: func(context.Context, *core.IntegrationWrite) error { return nil },
		CompleteIntegrationWriteFunc: func(context.Context, string, core.IntegrationWriteResult) (bool, error) {
			return true, nil
		},
		ListIntegrationWritesByIDFunc: func(context.Context, []string) ([]*core.IntegrationWrite, error) {
			return []*core.IntegrationWrite{{Status: core.IntegrationWriteIntent}}, nil
		},
	}
	runner := &fakeRunner{result: &httpaction.Result{StatusCode: 200, Data: map[string]any{}}}
	_, _ = writeledger.New(writeledger.Deps{Store: store, Runs: nil, Workflows: nil, PRLinks: nil, Now: time.Now}).Wrap(runner).RunAuthenticated(t.Context(), m, a, params, nil,
		httpaction.CallSite{ExecutionKey: "execution", Attempt: 2})
	return runner.calls > 0
}
