// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/hosteduse"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/store"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// holdingServer counts requests by path. It answers none of the first one on
// heldPath, which ends when its caller gives up.
type holdingServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen map[string]int
}

func newHoldingServer(t *testing.T, heldPath string) *holdingServer {
	s := &holdingServer{seen: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// The server only notices the caller leaving once the body is read.
		_, _ = io.Copy(io.Discard, req.Body)
		s.mu.Lock()
		s.seen[req.URL.Path]++
		held := req.URL.Path == heldPath && s.seen[req.URL.Path] == 1
		s.mu.Unlock()
		if held {
			<-req.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":"ok","status_code":200}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *holdingServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[path]
}

// runningActions is how many Action activities are pending with no cancel.
func (r *msgRig) runningActions() (n int) {
	r.t.Helper()
	d, err := r.client.DescribeWorkflowExecution(context.Background(), r.chat, "")
	require.NoError(r.t, err)
	for _, a := range d.GetPendingActivities() {
		if a.GetActivityType().GetName() == "Action" && a.GetState() != enumspb.PENDING_ACTIVITY_STATE_CANCEL_REQUESTED {
			n++
		}
	}
	return n
}

func ledgerOver(repo *db.TestDB) writeledger.Service {
	return writeledger.New(writeledger.Deps{Store: writeledger.NewLedger(store.NewIntegrationWriteExtStore(repo.ORM())), Runs: nil, Workflows: nil, PRLinks: nil, Now: time.Now})
}

const hostedExecutePath = "/internal/hosted-http/execute"

// hostedRig is a run of one hosted_use step with this method, then a report of
// what the step ended with. controller makes its calls.
func hostedRig(t *testing.T, controller *holdingServer, method string) *msgRig {
	t.Helper()
	source := strings.Replace(writeSource(writeAtTopLevel, "https://example.com", method), "uses: http/request@1\n", "uses: http/request@1\n      hosted_use: grant-test\n", 1)
	r := newMsgRigWithAction(t, source, func(repo *db.TestDB) *handlers.ActionActivity {
		hosted, err := hosteduse.New(hosteduse.Deps{Store: store.NewHostedHttpActionTicketExtStore(repo.ORM()),
			Worker: &configv1.WorkerConfig{HostedActionsUrl: controller.URL}, Sign: func() (string, error) { return "internal-token", nil }, HTTPClient: nil})
		require.NoError(t, err)
		return handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(netguard.New()), nil).
			WithLedger(ledgerOver(repo)).WithHostedExecutor(hosted)
	}, nil)
	// A ticket is issued for a live run of the chat's owner.
	_, err := r.repo.ORM().Exec(context.Background(), `UPDATE workflows SET owner_user_id = $1 WHERE id = $2`, r.user, r.chat)
	require.NoError(t, err)
	return r
}

// A hosted_use write paused with its call out is not made again on Resume: the
// run asks first, and continuing it makes the call.
func TestAPausedHostedWriteIsMadeOnceUntilSomeoneContinues(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	controller := newHoldingServer(t, hostedExecutePath)
	r := hostedRig(t, controller, "POST")
	run := r.start()
	testkit.Eventually(t, "the controller call", func() bool { return controller.count(hostedExecutePath) == 1 }, testkit.Within(40*time.Second))
	r.pauseStep()
	r.signal(wf.SignalResume)

	r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

	require.Equal(t, 1, controller.count(hostedExecutePath))
	r.signal(wf.SignalResume)
	r.complete(run)
	require.Equal(t, 2, controller.count(hostedExecutePath))
	r.has("assistant sent")
}

// With nobody there the step answers that the outcome is unknown.
func TestAPausedHostedWriteOfAnUnattendedRunIsNotMadeAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	controller := newHoldingServer(t, hostedExecutePath)
	r := hostedRig(t, controller, "POST")
	run := r.startUnattended()
	testkit.Eventually(t, "the controller call", func() bool { return controller.count(hostedExecutePath) == 1 }, testkit.Within(40*time.Second))
	r.pauseStep()
	r.signal(wf.SignalResume)

	r.complete(run)

	require.Equal(t, 1, controller.count(hostedExecutePath))
	r.has("assistant outcome_unknown " + types.WriteCutOffMessage)
}

// Reading again changes nothing, so Resume reads.
func TestAPausedHostedReadIsMadeAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	controller := newHoldingServer(t, hostedExecutePath)
	r := hostedRig(t, controller, "GET")
	run := r.start()
	testkit.Eventually(t, "the controller call", func() bool { return controller.count(hostedExecutePath) == 1 }, testkit.Within(40*time.Second))
	r.pauseStep()
	r.signal(wf.SignalResume)

	r.complete(run)

	require.Equal(t, 2, controller.count(hostedExecutePath))
	r.has("assistant sent")
}
