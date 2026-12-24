package engine_run_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/middleware"
)

// restServer serves f's EngineRunService as the API listener does: Connect on
// the mux (behind a test principal, standing in for the auth chain), the SSE
// route beside it, and vanguard's REST transcoder in front (serverkit,
// REST: true).
func restServer(t *testing.T, f *fixture) *httptest.Server {
	t.Helper()
	svc := engine_run.NewTestEngineRun(t, engine_run.WithEngineRunDeps(f.deps()))
	mux := http.NewServeMux()
	svc.Register(mux, testkit.ServerPrincipal(middleware.ContextWithClaims), connect.WithInterceptors(svcerr.Interceptor()))
	svc.RegisterHTTP(mux, nil)
	rest := serverkit.RESTHandler(mux, []string{"reliant.engine.v1.EngineRunService"}, testkit.Logger(t))
	require.NotNil(t, rest, "the engine.v1 REST routes build (an annotation vanguard cannot map turns REST off)")
	srv := httptest.NewServer(rest)
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, method, url, body string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(b)
}

// The rpcs annotated for REST answer their /engine/v1 URLs through the same
// handlers.
func TestRESTRoutes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA)
	f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
	srv := restServer(t, f)

	resp, body := do(t, http.MethodPost, srv.URL+"/engine/v1/runs", `{"workflow":"triage","endUser":"cust-7","metadata":{"ticket":"T-1"}}`)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var started struct {
		Run struct {
			ID       string            `json:"id"`
			EndUser  string            `json:"endUser"`
			Metadata map[string]string `json:"metadata"`
			Status   string            `json:"status"`
		} `json:"run"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &started))
	require.Equal(t, "cust-7", started.Run.EndUser)
	require.Equal(t, "RUN_STATUS_RUNNING", started.Run.Status)

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded", "")
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Contains(t, body, `"id":"seeded"`)

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs?pageSize=10", "")
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Contains(t, body, `"seeded"`)
	require.Contains(t, body, started.Run.ID)

	resp, body = do(t, http.MethodPost, srv.URL+"/engine/v1/runs/seeded:cancel", `{}`)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Contains(t, body, "RUN_STATUS_CANCELED")
	require.Len(t, f.runs.CancelRunCalls(), 1)

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/missing", "")
	require.Equal(t, http.StatusNotFound, resp.StatusCode, body)
}

// GET /engine/v1/runs/{run_id}/events is StreamRunEvents as server-sent
// events, resuming from after_seq or Last-Event-ID.
func TestEventsSSE(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA)
	f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE,
		core.RunLogRunStarted, core.RunLogNodeStarted, core.RunLogNodeCompleted, core.RunLogRunCompleted)
	srv := restServer(t, f)

	resp, body := do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded/events?after_seq=1", "")
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	require.Equal(t, []string{"2", "3", "4"}, sseIDs(body))
	require.Contains(t, body, "event: node.started\ndata: {")
	require.Contains(t, body, "event: run.completed\n")
	require.Contains(t, body, `"seq":"4"`)

	_, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded/events", "", "Last-Event-ID", "3")
	require.Equal(t, []string{"4"}, sseIDs(body), "an EventSource reconnect resumes after its last id")

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded/events?after_seq=nope", "")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/missing/events", "")
	require.Equal(t, http.StatusNotFound, resp.StatusCode, body)
	require.Contains(t, body, `"not_found"`)
}

// The SSE route is refused like the rpc it relays: an org without Engine is
// answered 403 engine_not_enabled before an event is read.
func TestEventsSSERefusedWithoutEngine(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA) // no org granted
	f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
	srv := restServer(t, f)

	resp, body := do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded/events", "")
	require.Equal(t, http.StatusForbidden, resp.StatusCode, body)
	require.Contains(t, body, `"permission_denied"`)
	require.Empty(t, f.events.EventsCalls())

	resp, body = do(t, http.MethodGet, srv.URL+"/engine/v1/runs/seeded", "")
	require.Equal(t, http.StatusForbidden, resp.StatusCode, body)
}

func sseIDs(body string) []string {
	var ids []string
	for _, line := range strings.Split(body, "\n") {
		if id, ok := strings.CutPrefix(line, "id: "); ok {
			ids = append(ids, id)
		}
	}
	return ids
}
