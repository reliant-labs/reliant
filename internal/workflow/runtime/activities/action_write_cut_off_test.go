// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/store"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// slowReceiver counts the requests that reach it, keeps their idempotency keys
// and answers none while hold is set. limit refuses one request for a rate
// limit.
type slowReceiver struct {
	*httptest.Server
	got   atomic.Int32
	hold  atomic.Bool
	limit atomic.Bool
	keys  chan string
}

func newSlowReceiver(t *testing.T) *slowReceiver {
	r := &slowReceiver{keys: make(chan string, 100)}
	r.hold.Store(true)
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.got.Add(1)
		r.keys <- req.Header.Get("Idempotency-Key")
		if r.limit.CompareAndSwap(true, false) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.hold.Load() {
			<-req.Context().Done()
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r.Close)
	return r
}

// sendRig runs a workflow whose one step makes method requests to srv, with 2
// seconds for each. method may carry further params of the step.
func sendRig(t *testing.T, srv *slowReceiver, method string) *msgRig {
	return actionRig(t, `
name: agent
entry: [send]
nodes:
  - id: send
    type: action
    timeout: 2s
    args:
      uses: http/request@1
      with: {url: "`+srv.URL+`/orders", method: `+method+`}
`)
}

// actionRig runs source with its action nodes recording in the write ledger and
// allowed to reach this machine.
func actionRig(t *testing.T, source string, ic ...interceptor.WorkerInterceptor) *msgRig {
	guard := netguard.New()
	guard.AllowLoopback = true
	return newMsgRigWithAction(t, source, func(repo *db.TestDB) *handlers.ActionActivity {
		return handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(guard), nil).
			WithLedger(writeledger.New(writeledger.Deps{Store: writeledger.NewLedger(store.NewIntegrationWriteExtStore(repo.ORM())), Runs: nil, Workflows: nil, PRLinks: nil, Now: time.Now}))
	}, ic)
}

// A write that runs out of its step's time is sent once and the run pauses.
// Continuing the run sends it again.
func TestAWriteOutOfTimeIsSentOnceUntilSomeoneContinues(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := sendRig(t, srv, "POST")
	run := r.start()

	r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

	require.EqualValues(t, 1, srv.got.Load())
	srv.hold.Store(false)
	r.signal(wf.SignalResume)
	r.complete(run)
	require.EqualValues(t, 2, srv.got.Load())
}

// With nobody there the run ends instead, having sent once.
func TestAWriteOutOfTimeEndsAnUnattendedRun(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := sendRig(t, srv, "POST")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	input := grantsWorkflowInput(r.chat, nil)
	input.Inputs[v2.InputKeyUnattended] = true
	run, err := r.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: r.chat, TaskQueue: "message-keys"}, "DynamicWorkflow", input)
	require.NoError(t, err)

	err = run.Get(ctx, nil)

	var app *temporal.ApplicationError
	require.ErrorAs(t, err, &app)
	require.Contains(t, err.Error(), types.WriteCutOffMessage)
	require.NotContains(t, err.Error(), types.WriteCutOffResume)
	require.EqualValues(t, 1, srv.got.Load())
}

// A PUT leaves the same whether it is made once or twice, so the step's
// retries make it again.
func TestAPutOutOfTimeIsMadeAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := sendRig(t, srv, "PUT")
	run := r.start()
	testkit.Eventually(t, "the second attempt", func() bool { return srv.got.Load() >= 2 }, testkit.Within(40*time.Second))
	srv.hold.Store(false)

	r.complete(run)
}

// A step's retries all send the idempotency key its first attempt sent, also
// one made from the time. Continuing the run works the key out again, so the
// service could not tell that request from the first: a person is asked before
// it is sent.
func TestAnIdempotencyKeyIsTheSameUntilSomeoneContinues(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := sendRig(t, srv, `POST, headers: {Idempotency-Key: "order-{{ now() }}"}`)
	run := r.start()

	r.waitError("") // the retries are used up

	require.Greater(t, len(srv.keys), 1, "the step was retried")
	first := <-srv.keys
	require.Greater(t, len(first), len("order-"))
	for len(srv.keys) > 0 {
		require.Equal(t, first, <-srv.keys)
	}
	srv.hold.Store(false)
	r.signal(wf.SignalResume)
	r.waitError(types.WriteCutOffMessage)
	require.Empty(t, srv.keys, "sent with another key before anybody was asked")

	r.signal(wf.SignalResume)
	r.complete(run)
	require.NotEqual(t, first, <-srv.keys)
}

// waitError waits until the chat shows an error with text.
func (r *msgRig) waitError(text string) {
	r.t.Helper()
	testkit.Eventually(r.t, "the chat shows: "+text, func() bool {
		var n int
		require.NoError(r.t, r.repo.ORM().QueryRow(context.Background(),
			`SELECT count(*) FROM chat_updates WHERE chat_id = $1 AND data::text LIKE '%' || $2 || '%' AND data::text LIKE '%retry_exhaustion%'`, r.chat, text).Scan(&n))
		return n > 0
	}, testkit.Within(40*time.Second))
}
