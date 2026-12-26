// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// recordingStore keeps what the activity wrapper writes about each attempt.
type recordingStore struct {
	rateLimitStore
	mu    sync.Mutex
	steps []*db.StepExecution
	cards []map[string]any
}

func (s *recordingStore) CreateStepExecution(_ context.Context, exec *db.StepExecution) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, exec)
	return nil
}

func (s *recordingStore) CreateChatUpdate(_ context.Context, _ string, kind reliantv1.ChatUpdateType, _, data string) error {
	if kind != db.UpdateTypeError {
		return nil
	}
	var card map[string]any
	if err := json.Unmarshal([]byte(data), &card); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append(s.cards, card)
	return nil
}

// controlPlaneCred is the broker's credential over a test control plane.
type controlPlaneCred struct{ srv *httptest.Server }

func (c controlPlaneCred) ConnectionID() string      { return "" }
func (c controlPlaneCred) Apply(*http.Request) error { return nil }
func (c controlPlaneCred) Scrub(s string) string     { return s }
func (c controlPlaneCred) Params() map[string]string {
	return map[string]string{reliantcloud.OrgParam: "org-1"}
}
func (c controlPlaneCred) Client() *http.Client { return c.srv.Client() }
func (c controlPlaneCred) Origin() *url.URL {
	u, _ := url.Parse(c.srv.URL)
	return u
}
func (c controlPlaneCred) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return c, nil
}

// A Reliant Cloud read that gets a 503 is tried once more on the step's own
// ladder. The first attempt is recorded as a failed attempt the chat is told
// nothing about, and the step's last attempt, which its outcome is read from,
// succeeded.
func TestActionNode_ReadThatFailedIsTriedOnceMore(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"unavailable","message":"try later"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	store := &recordingStore{}
	action := handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(netguard.New()), controlPlaneCred{srv: srv})
	outputs, starts := runActionNode(t, store, action, "reliant_cloud/release_health.get@1",
		map[string]*structpb.Value{"env_id": structpb.NewStringValue("env-1")})

	require.EqualValues(t, 200, outputs["status"])
	require.Equal(t, false, outputs["is_error"])
	require.Len(t, starts, 2)
	require.Equal(t, time.Second, starts[1].Sub(starts[0]), "the ladder's own first interval")

	store.mu.Lock()
	defer store.mu.Unlock()
	require.Len(t, store.steps, 2)
	require.False(t, *store.steps[0].Success)
	require.Contains(t, *store.steps[0].ErrorMessage, "integration read failed with HTTP 503; trying once more")
	require.True(t, *store.steps[1].Success)
	require.Empty(t, rundiagnostics.Failure([]*db.StepExecution{store.steps[1], store.steps[0]}),
		"a run that fails later is not blamed on the read that recovered")
	require.Empty(t, store.cards, "nothing in the chat would ever clear a retrying row")
}

// http/request@1 declares mutates: true whatever its method, so a GET that
// gets a 503 answers the graph at once.
func TestActionNode_HTTPRequestIsNeverTriedAgain(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	outputs, starts := runRateLimitedAction(t, srv)

	require.EqualValues(t, 503, outputs["status"])
	require.Equal(t, true, outputs["is_error"])
	require.Equal(t, true, outputs["retryable"])
	require.Len(t, starts, 1)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, calls)
}
