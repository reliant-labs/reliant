// Copyright (c) 2026 Reliant Labs
package interceptors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/pkg/middleware"
)

// endUserSessionScopes are what an end-user session token can carry (slice 1).
var endUserSessionScopes = []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide, fat.ScopeQuestionsAnswer}

// endUserNeverServices are services no rpc of which an end-user session may
// ever call: token minting and exchange, accounts, the end-user management
// itself (the app key's alone), and a person's approval and question
// decisions on reliant.v1 (Engine's own Decide/Answer are stream 6's).
var endUserNeverServices = []string{
	"reliant.v1.TokenService",
	"reliant.v1.AccountService",
	"reliant.v1.ApprovalService",
	"reliant.v1.QuestionService",
	"reliant.v1.RunService",
	"reliant.v1.SharingService",
	"reliant.v1.SettingsService",
	"reliant.engine.v1.EngineEndUserService",
}

// endUserHarness is saHarness with end-user session tokens, introspected
// through the JSON wire exactly as control-plane answers them: the app's
// service account, serviceAccount true, endUserId set.
type endUserHarness struct {
	*saHarness
	endUserA  string // bound to eu-a, the session scopes
	endUserB  string // bound to eu-b
	allScopes string // bound to eu-a, wrongly holding every scope (a control-plane bug)
	expired   string // a session token control-plane says is no longer live
	appKey    string // the service account's own key: no binding
}

func newEndUserHarness(t *testing.T, rpcs []rpc) *endUserHarness {
	t.Helper()
	h := &endUserHarness{saHarness: &saHarness{seen: map[string]reached{}}}
	tokens := map[string]string{}
	mint := func(scopes []fat.Scope, endUser string, active bool) string {
		m, err := fat.Mint()
		require.NoError(t, err)
		names := make([]string, 0, len(scopes))
		for _, s := range scopes {
			names = append(names, string(s))
		}
		list, err := json.Marshal(names)
		require.NoError(t, err)
		if !active {
			tokens[m.Plaintext] = `{"active":false}`
			return m.Plaintext
		}
		binding := ""
		if endUser != "" {
			binding = `,"endUserId":"` + endUser + `"`
		}
		tokens[m.Plaintext] = `{"active":true,"tokenId":"tok-` + m.DisplayPrefix + `","orgId":"org-acme",` +
			`"actingUserId":"svc-user-1","scopes":` + string(list) + `,"serviceAccount":true` + binding + `}`
		return m.Plaintext
	}
	h.endUserA = mint(endUserSessionScopes, "eu-a", true)
	h.endUserB = mint(endUserSessionScopes, "eu-b", true)
	all := append([]fat.Scope{fat.ScopeReliantAPI}, serviceAccountKeyScopes...)
	h.allScopes = mint(append(all, endUserSessionScopes...), "eu-a", true)
	h.expired = mint(endUserSessionScopes, "eu-a", false)
	h.appKey = mint(serviceAccountKeyScopes, "", true)
	h.serve(t, rpcs, tokens)
	return h
}

// Every reliant rpc (reliant.v1 and reliant.engine.v1), driven through the
// real interceptor with an end-user session token from a fake control plane
// speaking the JSON wire: an allowlisted one reaches its handler bound to its
// end user; every other one is refused end_user_session_not_allowed and its
// handler never runs, even when the token (wrongly) holds every scope. A
// public rpc is not authenticated at all.
func TestEndUserSessionReachesOnlyItsAllowlist(t *testing.T) {
	rpcs := reliantRPCs(t)
	var engine int
	for _, r := range rpcs {
		if strings.HasPrefix(r.procedure, "/reliant.engine.v1.") {
			engine++
		}
	}
	require.Positive(t, engine, "the registry holds reliant.engine.v1's rpcs")
	h := newEndUserHarness(t, rpcs)

	for _, r := range rpcs {
		t.Run(strings.TrimPrefix(r.procedure, "/"), func(t *testing.T) {
			if _, public := middleware.UnauthenticatedProcedures[r.procedure]; public {
				res := h.call(t, r, h.endUserA)
				require.True(t, res.reached, "a public rpc is never refused: %+v", res)
				require.Equal(t, reached{}, res.saw, "a public rpc runs with no caller")
				require.False(t, endUserProcedures[r.procedure], "a public rpc needs no allowlist entry")
				return
			}
			for name, bearer := range map[string]string{"session scopes": h.endUserA, "every scope": h.allScopes} {
				res := h.call(t, r, bearer)
				if endUserProcedures[r.procedure] {
					require.True(t, res.reached, "%s: an allowlisted rpc reaches its handler: %+v", name, res)
					require.Equal(t, reached{user: "svc-user-1", serviceAccount: true, endUser: "eu-a"}, res.saw, name)
					continue
				}
				require.False(t, res.reached, "%s: an end-user session reached %s", name, r.procedure)
				require.Equal(t, connect.CodePermissionDenied, res.code, "%s: %+v", name, res)
				require.Equal(t, auth.ReasonEndUserSessionNotAllowed, res.reason, "%s: %+v", name, res)
			}
		})
	}
}

// The app key (the same service account, unbound) is not refused by the
// end-user rule: it reaches EngineEndUserService, which an end-user session
// never does.
func TestAppKeyIsNotAnEndUserSession(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	r := rpc{procedure: enginev1connect.EngineEndUserServiceCreateSessionTokenProcedure}
	res := h.call(t, r, h.appKey)
	require.True(t, res.reached, "%+v", res)
	require.Equal(t, reached{user: "svc-user-1", serviceAccount: true}, res.saw)

	res = h.call(t, r, h.endUserA)
	require.False(t, res.reached)
	require.Equal(t, auth.ReasonEndUserSessionNotAllowed, res.reason)
}

// A session token can never mint: CreateSessionToken, reliant.v1
// TokenService.CreateToken and every other minting rpc are refused before
// any handler runs. (ExchangeToken and GetGitToken read their own bearer and
// refuse it: token.TestEndUserSessionTokenCannotBeExchanged.)
func TestEndUserSessionCannotMint(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	for _, procedure := range []string{
		enginev1connect.EngineEndUserServiceCreateSessionTokenProcedure,
		"/reliant.v1.TokenService/CreateToken",
		"/reliant.v1.TokenService/UpdateToken",
	} {
		res := h.call(t, rpc{procedure: procedure}, h.allScopes)
		require.False(t, res.reached, procedure)
		require.Equal(t, connect.CodePermissionDenied, res.code, procedure)
		require.Equal(t, auth.ReasonEndUserSessionNotAllowed, res.reason, procedure)
	}
}

// An expired (or revoked) session token is not live: Unauthenticated, and no
// handler runs.
func TestExpiredEndUserSessionIsRefused(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	res := h.call(t, rpc{procedure: enginev1connect.EngineRunServiceGetRunProcedure}, h.expired)
	require.False(t, res.reached)
	require.Equal(t, connect.CodeUnauthenticated, res.code, "%+v", res)
}

// The allowlist names real rpcs only, never a public one, and never one of
// the services an end user may never reach.
func TestEndUserAllowlistHygiene(t *testing.T) {
	real := map[string]bool{}
	for _, r := range reliantRPCs(t) {
		real[r.procedure] = true
	}
	for procedure := range endUserProcedures {
		require.True(t, real[procedure], "endUserProcedures[%q] names no rpc: remove it", procedure)
		_, public := middleware.UnauthenticatedProcedures[procedure]
		require.False(t, public, procedure)
		require.False(t, strings.HasPrefix(procedure, "/reliant.v1."), "%s: an end user never reaches reliant.v1", procedure)
		for _, s := range endUserNeverServices {
			require.False(t, strings.HasPrefix(procedure, "/"+s+"/"), "%s is never an end user's, but %s is allowlisted", s, procedure)
		}
	}
	services := map[string]bool{}
	for p := range real {
		services[strings.Split(strings.TrimPrefix(p, "/"), "/")[0]] = true
	}
	for _, s := range endUserNeverServices {
		require.True(t, services[s], "endUserNeverServices names %s, which does not exist", s)
	}
}

// THE SLICE-1 EXIT CRITERION through the real interceptor: end user A's
// session cannot read end user B's run. reliant.v1's run reads are refused it
// outright (though the app key reaches them); Engine's GetRun is allowlisted,
// and the binding the interceptor installs is what its handler's authz
// decision reads: A reads A's run and is NotFound on B's, and B the reverse.
// (internal/handlers/engine_run's TestEndUserSessionSeesOnlyItsOwnRuns drives
// the real handler, its list, its stream and its SSE route.)
func TestEndUserACannotReadEndUserBsRunThroughTheAPI(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	for _, procedure := range []string{"/reliant.v1.RunService/GetRun", "/reliant.v1.RunService/ListRuns"} {
		res := h.call(t, rpc{procedure: procedure}, h.endUserA)
		require.False(t, res.reached, procedure)
		require.Equal(t, auth.ReasonEndUserSessionNotAllowed, res.reason, procedure)
	}
	require.True(t, h.call(t, rpc{procedure: "/reliant.v1.RunService/GetRun"}, h.appKey).reached,
		"the app key reads its runs")

	procedure := enginev1connect.EngineRunServiceGetRunProcedure
<<<<<<< HEAD
	require.True(t, endUserProcedures[procedure])
=======
	// As stream 1 will list it: allowlisted for end users and service
	// accounts, under runs:read.
	previousEndUser, hadEndUser := endUserProcedures[procedure]
	previousServiceAccount, hadServiceAccount := serviceAccountProcedures[procedure]
	previousScope, hadScope := procedureScopes[procedure]
	endUserProcedures[procedure] = true
	serviceAccountProcedures[procedure] = true
	procedureScopes[procedure] = fat.ScopeRunsRead
	t.Cleanup(func() {
		if hadEndUser {
			endUserProcedures[procedure] = previousEndUser
		} else {
			delete(endUserProcedures, procedure)
		}
		if hadServiceAccount {
			serviceAccountProcedures[procedure] = previousServiceAccount
		} else {
			delete(serviceAccountProcedures, procedure)
		}
		if hadScope {
			procedureScopes[procedure] = previousScope
		} else {
			delete(procedureScopes, procedure)
		}
	})

>>>>>>> refs/remotes/origin/main
	runs := map[string]*core.Chat{ // a run is decided through its chat
		"run-a": {ID: "chat-a", UserID: "svc-user-1", OrgID: strPtr("org-acme"), EndUserID: strPtr("eu-a")},
		"run-b": {ID: "chat-b", UserID: "svc-user-1", OrgID: strPtr("org-acme"), EndUserID: strPtr("eu-b")},
	}
	getRun := connect.NewUnaryHandler(procedure,
		func(ctx context.Context, req *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
			user, _ := auth.GetUserIDFromContext(ctx)
			ctx = authz.WithMembership(ctx, orgMember{})
			if chat := runs[req.Header().Get("X-Run")]; chat == nil || !authz.CanReadChat(ctx, user, chat) {
				return nil, svcerr.ToConnect(svcerr.NotFound("run"))
			}
			return connect.NewResponse(&emptypb.Empty{}), nil
		}, connect.WithInterceptors(h.interceptor))
	srv := httptest.NewServer(getRun)
	t.Cleanup(srv.Close)

	read := func(bearer, run string) connect.Code {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+procedure, strings.NewReader("{}"))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-Run", run)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return 0
		}
		var e struct {
			Code string `json:"code"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&e))
		var code connect.Code
		require.NoError(t, code.UnmarshalText([]byte(e.Code)))
		return code
	}
	require.Equal(t, connect.Code(0), read(h.endUserA, "run-a"), "A reads A's run")
	require.Equal(t, connect.CodeNotFound, read(h.endUserA, "run-b"), "A is NotFound on B's run")
	require.Equal(t, connect.Code(0), read(h.endUserB, "run-b"), "B reads B's run")
	require.Equal(t, connect.CodeNotFound, read(h.endUserB, "run-a"), "B is NotFound on A's run")
}

// D4 through the real interceptor: only an end-user session token reaches
// Engine's Decide and Answer. The app key (the same service account,
// unbound), whatever its scopes, and a person's access token are refused
// end_user_session_required before any handler runs; the handler refuses
// them again (auth.RequireEndUserDecider). Never StartRun or CancelRun for
// an end user.
func TestOnlyAnEndUserSessionDecidesThroughEngine(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	sa := newSAHarness(t, reliantRPCs(t))
	for _, procedure := range []string{enginev1connect.EngineApprovalServiceDecideProcedure, enginev1connect.EngineApprovalServiceAnswerProcedure} {
		for name, call := range map[string]func() outcome{
			"app key":        func() outcome { return h.call(t, rpc{procedure: procedure}, h.appKey) },
			"app key + api":  func() outcome { return sa.call(t, rpc{procedure: procedure}, sa.saWithAPI) },
			"person's token": func() outcome { return sa.call(t, rpc{procedure: procedure}, sa.person) },
		} {
			res := call()
			require.False(t, res.reached, "%s reached %s", name, procedure)
			require.Equal(t, connect.CodePermissionDenied, res.code, "%s: %+v", name, res)
			require.Equal(t, auth.ReasonEndUserSessionRequired, res.reason, "%s: %+v", name, res)
		}
		res := h.call(t, rpc{procedure: procedure}, h.endUserA)
		require.True(t, res.reached, "%+v", res)
		require.Equal(t, reached{user: "svc-user-1", serviceAccount: true, endUser: "eu-a"}, res.saw)
	}
	for _, procedure := range []string{enginev1connect.EngineRunServiceStartRunProcedure, enginev1connect.EngineRunServiceCancelRunProcedure} {
		require.False(t, endUserProcedures[procedure], "%s is never an end user's", procedure)
		res := h.call(t, rpc{procedure: procedure}, h.allScopes)
		require.False(t, res.reached, procedure)
		require.Equal(t, auth.ReasonEndUserSessionNotAllowed, res.reason, procedure)
	}
}

// An expired end-user session token never decides: Unauthenticated, and no
// handler runs.
func TestExpiredEndUserSessionCannotDecide(t *testing.T) {
	h := newEndUserHarness(t, reliantRPCs(t))
	for _, procedure := range []string{enginev1connect.EngineApprovalServiceDecideProcedure, enginev1connect.EngineApprovalServiceAnswerProcedure} {
		res := h.call(t, rpc{procedure: procedure}, h.expired)
		require.False(t, res.reached, procedure)
		require.Equal(t, connect.CodeUnauthenticated, res.code, "%+v", res)
	}
}

// orgMember: every caller is a live member of every org.
type orgMember struct{}

func (orgMember) IsMember(context.Context, string, string) (bool, bool, error) {
	return true, true, nil
}

func strPtr(s string) *string { return &s }
