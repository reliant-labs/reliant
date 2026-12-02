package engine_run_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// End users (dev-docs/design/reliant-engine.md §4.2, D3): an end-user
// session token reads only its own end user's runs, their events and their
// stream (Connect and SSE); the app key reads every run of its org.

// boundServer serves f's EngineRunService, Connect and the SSE route, behind
// a stand-in for the auth chain: each request is bound to its bearer as the
// token authority introspects it (auth.Verified.Bind), the binding an
// end-user session token carries included.
type boundServer struct {
	url       string
	authority *tokenauthority.Memory
	appKey    string
	// sessionFrom is the app key's token id, what sessions are minted from.
	sessionFrom string
}

func newBoundServer(t *testing.T, f *fixture) *boundServer {
	t.Helper()
	b := &boundServer{authority: tokenauthority.NewMemory()}
	key, err := tokenauthority.MintMemoryServiceAccountKey(b.authority, orgA, appUser, fat.ScopeRunsStart, fat.ScopeRunsRead, fat.ScopeRunsControl)
	require.NoError(t, err)
	b.appKey = key.Plaintext
	svc := engine_run.NewTestEngineRun(t, engine_run.WithEngineRunDeps(f.deps()))
	mux := http.NewServeMux()
	svc.Register(mux, connect.WithInterceptors(svcerr.Interceptor()))
	svc.RegisterHTTP(mux, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, p, err := auth.ClaimsForAccessToken(r.Context(), b.authority, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r.WithContext(auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(r.Context())))
	}))
	t.Cleanup(srv.Close)
	b.url = srv.URL
	// Sessions are minted from the app key, as CreateSessionToken mints them.
	b.sessionFrom = key.TokenID
	return b
}

func (b *boundServer) session(t *testing.T, endUserID string) string {
	t.Helper()
	s, err := b.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
		SubjectTokenID: b.sessionFrom, OrgID: orgA, EndUserID: endUserID, Scopes: []fat.Scope{fat.ScopeRunsRead},
	})
	require.NoError(t, err)
	return s.Plaintext
}

func (b *boundServer) client(bearer string) enginev1connect.EngineRunServiceClient {
	return enginev1connect.NewEngineRunServiceClient(http.DefaultClient, b.url, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+bearer)
				return next(ctx, req)
			}
		}), streamBearer(bearer)))
}

// streamBearer sets the bearer on a client stream's request.
type streamBearer string

func (streamBearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }
func (s streamBearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", "Bearer "+string(s))
		return conn
	}
}
func (streamBearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// seedEndUserRun is seedRun for the end user endUserID ("" for the app's own
// run), external id ext.
func (f *fixture) seedEndUserRun(id, endUserID, ext string) {
	f.seedRun(id, orgA, reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED, core.RunLogRunStarted, core.RunLogRunCompleted)
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.recs[id]
	v.EndUserID, v.EndUser = endUserID, ext
	f.recs[id] = v
}

func runIDs(runs []*pb.Run) []string {
	var out []string
	for _, r := range runs {
		out = append(out, r.GetId())
	}
	sort.Strings(out)
	return out
}

func streamAll(t *testing.T, c enginev1connect.EngineRunServiceClient, runID string) (int, error) {
	t.Helper()
	s, err := c.StreamRunEvents(context.Background(), connect.NewRequest(&pb.StreamRunEventsRequest{RunId: runID}))
	if err != nil {
		return 0, err
	}
	n := 0
	for s.Receive() {
		if s.Msg().GetEvent() != nil {
			n++
		}
	}
	return n, s.Err()
}

func sse(t *testing.T, b *boundServer, bearer, runID string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, b.url+"/engine/v1/runs/"+runID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// THE SLICE-1 EXIT CRITERION for Engine's own reads: end user A's session
// sees A's run, its events and its stream (Connect and SSE), and nothing of
// B's or of the app's own; the app key sees every run of its org.
func TestEndUserSessionSeesOnlyItsOwnRuns(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	f.seedEndUserRun("run-a", "eu-a", "cust-a")
	f.seedEndUserRun("run-b", "eu-b", "cust-b")
	f.seedEndUserRun("run-app", "", "")
	b := newBoundServer(t, f)
	a := b.client(b.session(t, "eu-a"))

	_, err := a.GetRun(context.Background(), connect.NewRequest(&pb.GetRunRequest{RunId: "run-a"}))
	require.NoError(t, err)
	for _, id := range []string{"run-b", "run-app", "run-none"} {
		_, err := a.GetRun(context.Background(), connect.NewRequest(&pb.GetRunRequest{RunId: id}))
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%s: %v", id, err)
	}

	// The list is pinned to A, whatever end_user the request names.
	for _, named := range []*string{nil, ptr("cust-b"), ptr("cust-a")} {
		resp, err := a.ListRuns(context.Background(), connect.NewRequest(&pb.ListRunsRequest{EndUser: named}))
		require.NoError(t, err)
		if named != nil && *named == "cust-b" {
			require.Empty(t, resp.Msg.GetRuns())
			continue
		}
		require.Equal(t, []string{"run-a"}, runIDs(resp.Msg.GetRuns()))
	}

	n, err := streamAll(t, a, "run-a")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	_, err = streamAll(t, a, "run-b")
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%v", err)

	status, body := sse(t, b, b.session(t, "eu-a"), "run-a")
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, "event: run.completed")
	status, body = sse(t, b, b.session(t, "eu-a"), "run-b")
	require.Equal(t, http.StatusNotFound, status, body)

	// The app key reads every run of its org.
	app := b.client(b.appKey)
	resp, err := app.ListRuns(context.Background(), connect.NewRequest(&pb.ListRunsRequest{}))
	require.NoError(t, err)
	require.Equal(t, []string{"run-a", "run-app", "run-b"}, runIDs(resp.Msg.GetRuns()))
	_, err = app.GetRun(context.Background(), connect.NewRequest(&pb.GetRunRequest{RunId: "run-b"}))
	require.NoError(t, err)
	n, err = streamAll(t, app, "run-b")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	status, body = sse(t, b, b.appKey, "run-b")
	require.Equal(t, http.StatusOK, status, body)
}

// StartRun resolves end_user to its principal in the app's org and
// attributes the run's chat to it; an end-user session never starts a run.
func TestStartRunAttributesTheEndUser(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	b := newBoundServer(t, f)

	resp, err := b.client(b.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf", EndUser: "cust-7"}))
	require.NoError(t, err)
	require.Equal(t, "eu-cust-7", f.startedFor[resp.Msg.GetRun().GetId()])
	calls := f.endUsers.ResolveCalls()
	require.Len(t, calls, 1)
	require.Equal(t, orgA, calls[0].OrgID)
	require.Equal(t, "cust-7", calls[0].ExternalID)

	resp, err = b.client(b.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
	require.NoError(t, err)
	require.Empty(t, f.startedFor[resp.Msg.GetRun().GetId()], "no end_user attributes nothing")

	_, err = b.client(b.session(t, "eu-a")).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf", EndUser: "cust-a"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "%v", err)
	require.Len(t, f.endUsers.ResolveCalls(), 1)
}

func ptr(s string) *string { return &s }
