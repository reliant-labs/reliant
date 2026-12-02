// Copyright (c) 2025 Reliant Labs
package interceptors

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/emptypb"

<<<<<<< HEAD
	_ "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
=======
>>>>>>> origin/main
	_ "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/pkg/middleware"
)

// serviceAccountKeyScopes are the only scopes a service-account key can hold
<<<<<<< HEAD
// (control-plane's closed key-scope list, accesstoken.ServiceAccountKeyScopes;
// engine design §4.1, D2). billing:read joins it with Engine's usage read
// (owner decision 2026-12-01), in control-plane's engine/1-metering PR.
=======
// (control-plane's closed key-scope list; engine design §4.1, D2).
>>>>>>> origin/main
var serviceAccountKeyScopes = []fat.Scope{
	fat.ScopeRunsStart, fat.ScopeRunsRead, fat.ScopeRunsControl,
	fat.ScopeTriggersFire, fat.ScopeTriggersManage,
	fat.ScopeInboxRead, fat.ScopeInboxManage,
<<<<<<< HEAD
	fat.ScopeBillingRead,
}

// serviceAccountServices are the services whose key-scoped rpcs make up the
// allowlist.
var serviceAccountServices = map[string]bool{
	"reliant.v1.RunService":                          true,
	"reliant.v1.TriggerService":                      true,
	"reliant.v1.InboxService":                        true,
	"reliant.engine.v1.EngineRunService":             true,
	"reliant.engine.v1.EngineWorkflowService":        true,
	"reliant.engine.v1.EngineWebhookEndpointService": true,
	"reliant.engine.v1.EngineEndUserService":         true,
	"reliant.engine.v1.EngineUsageService":           true,
	"reliant.engine.v1.EngineApprovalService":        true,
}

// serviceOf is the full name of procedure's service.
func serviceOf(procedure string) string {
	return strings.Split(strings.TrimPrefix(procedure, "/"), "/")[0]
=======
>>>>>>> origin/main
}

// humanOnlyServices are services no rpc of which a service account may ever
// call: approvals (D4: an app key never decides an approval), token minting
// and exchange, org AI accounts, account deletion, sharing, personal settings
// (who pays for your AI in an org), automation takeover and a person's own AI
// accounts. Billing, payment, org membership and roles are not reliant.v1
// rpcs: they are control-plane's (controlplane.v1), refused there.
var humanOnlyServices = []string{
	"reliant.v1.ApprovalService",
	"reliant.v1.TokenService",
	"reliant.v1.OrgProviderAccountService",
	"reliant.v1.AccountService",
	"reliant.v1.SharingService",
	"reliant.v1.SettingsService",
	"reliant.v1.AutomationTakeoverService",
	"reliant.v1.ProviderAccountService",
}

// humanOnlyProcedures are single rpcs of otherwise mixed services that a
// service account may never call.
var humanOnlyProcedures = []string{
	"/reliant.v1.QuestionService/ResolveQuestion",
	"/reliant.v1.ProjectService/MoveProjectToOrg",
}

// rpc is one method of a service the API serves.
type rpc struct {
	procedure string
	streaming bool
}

// reliantRPCs is every rpc of every service in the reliant.* proto packages:
// what the API server mounts behind the AuthInterceptor (every service it
// serves is reliant.v1; another reliant package that grows a service is
// covered the day it does).
func reliantRPCs(t *testing.T) []rpc {
	t.Helper()
	var out []rpc
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(fd.Package()), "reliant.") {
			return true
		}
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			for j := 0; j < sd.Methods().Len(); j++ {
				md := sd.Methods().Get(j)
				out = append(out, rpc{
					procedure: "/" + string(sd.FullName()) + "/" + string(md.Name()),
					streaming: md.IsStreamingClient() || md.IsStreamingServer(),
				})
			}
		}
		return true
	})
	require.Greater(t, len(out), 100, "the registry holds the app's rpcs")
	sort.Slice(out, func(i, j int) bool { return out[i].procedure < out[j].procedure })
	return out
}

// reached is what the handler behind the interceptor saw.
type reached struct {
	user           string
	serviceAccount bool
	endUser        string
}

// saHarness serves every reliant rpc behind the real AuthInterceptor, wired as
// production wires it (grpc.NewUserAuth): the deployment's public procedures,
// and access tokens introspected by accesstokenclient's Client through the
// CachedIntrospector, against a fake control plane speaking the
// AccessTokenInternalService JSON wire. A unary rpc is called over HTTP; a
// streaming one through WrapStreamingHandler.
type saHarness struct {
	interceptor *AuthInterceptor
	url         string

	mu   sync.Mutex
	seen map[string]reached

	serviceAccount string // an active token, serviceAccount: true, the key scopes
	saWithAPI      string // the same, plus reliant:api (a control-plane bug)
	person         string // an active token, serviceAccount absent, the key scopes plus reliant:api
}

func newSAHarness(t *testing.T, rpcs []rpc) *saHarness {
	t.Helper()
	h := &saHarness{seen: map[string]reached{}}
	tokens := map[string]string{} // plaintext → introspection JSON
	mint := func(user string, scopes []fat.Scope, extra string) string {
		m, err := fat.Mint()
		require.NoError(t, err)
		names := make([]string, 0, len(scopes))
		for _, s := range scopes {
			names = append(names, string(s))
		}
		list, err := json.Marshal(names)
		require.NoError(t, err)
		tokens[m.Plaintext] = `{"active":true,"tokenId":"tok-` + m.DisplayPrefix + `","orgId":"org-acme",` +
			`"actingUserId":"` + user + `","scopes":` + string(list) + extra + `}`
		return m.Plaintext
	}
	h.serviceAccount = mint("svc-user-1", serviceAccountKeyScopes, `,"serviceAccount":true`)
	h.saWithAPI = mint("svc-user-1", append([]fat.Scope{fat.ScopeReliantAPI}, serviceAccountKeyScopes...), `,"serviceAccount":true`)
	h.person = mint("person-1", append([]fat.Scope{fat.ScopeReliantAPI}, serviceAccountKeyScopes...), ``)
	h.serve(t, rpcs, tokens)
	return h
}

// serve mounts every unary rpc of rpcs behind the real interceptor, which
// introspects through a fake control plane answering tokens (plaintext →
// introspection JSON; any other token is inactive).
func (h *saHarness) serve(t *testing.T, rpcs []rpc, tokens map[string]string) {
	t.Helper()
	cp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"token"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != accesstokenclient.ServicePath+"Introspect" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"unimplemented"}`))
			return
		}
		out, ok := tokens[body.Token]
		if !ok {
			out = `{"active":false}`
		}
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(cp.Close)

	interceptor, err := NewAuthInterceptor(auth.Settings{Mode: auth.ModeAPIKey, APIKey: "sa-harness-shared-key"},
		middleware.UnauthenticatedProcedures)
	require.NoError(t, err)
<<<<<<< HEAD
	client := accesstokenclient.New(accesstokenclient.Deps{BaseURL: cp.URL, Sign: func() (string, error) { return "signed", nil }})
=======
	client := accesstokenclient.New(accesstokenclient.Deps{BaseURL: cp.URL, Sign: func() (string, error) { return "signed", nil }, HTTPClient: cp.Client()})
>>>>>>> origin/main
	interceptor.SetAccessTokenIntrospector(accesstokenclient.NewCachedIntrospector(client))
	h.interceptor = interceptor

	mux := http.NewServeMux()
	for _, r := range rpcs {
		if r.streaming {
			continue
		}
		procedure := r.procedure
		mux.Handle(procedure, connect.NewUnaryHandler(procedure,
			func(ctx context.Context, _ *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
				h.record(ctx, procedure)
				return connect.NewResponse(&emptypb.Empty{}), nil
			}, connect.WithInterceptors(interceptor)))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h.url = srv.URL
}

func (h *saHarness) record(ctx context.Context, procedure string) {
	user, _ := auth.GetUserIDFromContext(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	endUser, _ := auth.EndUserID(ctx)
	h.seen[procedure] = reached{user: user, serviceAccount: auth.IsServiceAccount(ctx), endUser: endUser}
}

// outcome is how far a call got: reached the handler (with what it saw), or
// the refusal's code and reason.
type outcome struct {
	reached bool
	saw     reached
	code    connect.Code
	reason  string
	message string
}

func (h *saHarness) call(t *testing.T, r rpc, bearer string) outcome {
	t.Helper()
	h.mu.Lock()
	delete(h.seen, r.procedure)
	h.mu.Unlock()

	var out outcome
	if r.streaming {
		conn := &fakeStreamConn{
			spec:   connect.Spec{Procedure: r.procedure, StreamType: connect.StreamTypeBidi},
			header: http.Header{"Authorization": {"Bearer " + bearer}},
		}
		err := h.interceptor.WrapStreamingHandler(func(ctx context.Context, _ connect.StreamingHandlerConn) error {
			h.record(ctx, r.procedure)
			return nil
		})(context.Background(), conn)
		if err != nil {
			out.code = connect.CodeOf(err)
			var ce *connect.Error
			if errors.As(err, &ce) {
				out.reason, out.message = ce.Meta().Get(svcerr.ReasonHeader), ce.Message()
			}
		}
	} else {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, h.url+r.procedure, strings.NewReader("{}"))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		if resp.StatusCode != http.StatusOK {
			var e struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(body, &e), string(body))
			require.NoError(t, out.code.UnmarshalText([]byte(e.Code)), e.Code)
			out.reason, out.message = resp.Header.Get(svcerr.ReasonHeader), e.Message
		}
	}
	h.mu.Lock()
	out.saw, out.reached = h.seen[r.procedure]
	h.mu.Unlock()
	return out
}

// fakeStreamConn is the request side of a streaming rpc, as the interceptor
// reads it.
type fakeStreamConn struct {
	spec   connect.Spec
	header http.Header
}

func (c *fakeStreamConn) Spec() connect.Spec           { return c.spec }
func (c *fakeStreamConn) Peer() connect.Peer           { return connect.Peer{} }
func (c *fakeStreamConn) Receive(any) error            { return io.EOF }
func (c *fakeStreamConn) RequestHeader() http.Header   { return c.header }
func (c *fakeStreamConn) Send(any) error               { return nil }
func (c *fakeStreamConn) ResponseHeader() http.Header  { return http.Header{} }
func (c *fakeStreamConn) ResponseTrailer() http.Header { return http.Header{} }

// Every reliant rpc, driven through the real interceptor as a service
// account: an allowlisted one reaches its handler as that service account;
// every other one is refused person_required and its handler never runs —
// even when the key (wrongly) holds reliant:api. A public rpc
// (auth_required: false) is not authenticated at all, so the token is not
// consulted and the handler sees no caller: the three public TokenService
// rpcs read the bearer themselves and accept only daemon:connect or
// reliant:api, which a service-account key never holds.
func TestServiceAccountReachesOnlyItsAllowlist(t *testing.T) {
	rpcs := reliantRPCs(t)
	h := newSAHarness(t, rpcs)

	for _, r := range rpcs {
		t.Run(strings.TrimPrefix(r.procedure, "/"), func(t *testing.T) {
			if _, public := middleware.UnauthenticatedProcedures[r.procedure]; public {
				res := h.call(t, r, h.serviceAccount)
				require.True(t, res.reached, "a public rpc is never refused: %+v", res)
				require.Equal(t, reached{}, res.saw, "a public rpc runs with no caller, never as the service account")
				require.False(t, serviceAccountProcedures[r.procedure], "a public rpc needs no allowlist entry")
				return
			}
			for name, bearer := range map[string]string{"key scopes": h.serviceAccount, "key scopes plus reliant:api": h.saWithAPI} {
				res := h.call(t, r, bearer)
<<<<<<< HEAD
				if endUserOnlyProcedures[r.procedure] {
					require.False(t, res.reached, "%s: the app key reached %s, an end user's alone", name, r.procedure)
					require.Equal(t, auth.ReasonEndUserSessionRequired, res.reason, "%s: %+v", name, res)
					continue
				}
=======
>>>>>>> origin/main
				if serviceAccountProcedures[r.procedure] {
					require.True(t, res.reached, "%s: an allowlisted rpc reaches its handler: %+v", name, res)
					require.Equal(t, reached{user: "svc-user-1", serviceAccount: true}, res.saw,
						"%s: the handler runs as the service account and knows it", name)
					continue
				}
				require.False(t, res.reached, "%s: a service account reached a human-only rpc", name)
				require.Equal(t, connect.CodePermissionDenied, res.code, "%s: %+v", name, res)
				require.Equal(t, auth.ReasonPersonRequired, res.reason, "%s: %+v", name, res)
				require.Contains(t, res.message, "only a person can call "+strings.TrimPrefix(r.procedure, "/"), name)
				require.Contains(t, res.message, "service accounts may call only", name)
			}
		})
	}
}

// The rule is about service accounts, not tokens: a person's access token with
// the same key scopes (plus reliant:api) is never refused person_required by
// it, and reaches every authenticated rpc but the approval decisions, which
// need approvals:decide granted (explicitScopeProcedures).
func TestPersonTokenIsNotRefusedByTheServiceAccountRule(t *testing.T) {
	rpcs := reliantRPCs(t)
	h := newSAHarness(t, rpcs)

	for _, r := range rpcs {
		if _, public := middleware.UnauthenticatedProcedures[r.procedure]; public {
			continue
		}
		res := h.call(t, r, h.person)
		require.NotEqual(t, auth.ReasonPersonRequired, res.reason, "%s refused a person's token as a service account", r.procedure)
<<<<<<< HEAD
		if endUserOnlyProcedures[r.procedure] {
			require.Equal(t, auth.ReasonEndUserSessionRequired, res.reason, r.procedure)
			continue
		}
=======
>>>>>>> origin/main
		if explicitScopeProcedures[r.procedure] {
			require.Equal(t, fat.ReasonScopeMissing, res.reason, r.procedure)
			continue
		}
		require.True(t, res.reached, "%s: %+v", r.procedure, res)
		require.Equal(t, reached{user: "person-1"}, res.saw, "%s: a person's token is no service account", r.procedure)
	}
}

<<<<<<< HEAD
// The allowlist is exactly the run, trigger, inbox, Engine run and Engine
// usage rpcs whose scope a service-account key can hold: every entry names a real rpc (no stale row),
=======
// The allowlist is exactly the run, trigger and inbox rpcs whose scope a
// service-account key can hold: every entry names a real rpc (no stale row),
>>>>>>> origin/main
// needs one of those scopes, and every such rpc is on it.
func TestServiceAccountAllowlistIsTheKeyScopedRPCs(t *testing.T) {
	real := map[string]bool{}
	for _, r := range reliantRPCs(t) {
		real[r.procedure] = true
	}
	keyScope := map[fat.Scope]bool{}
	for _, s := range serviceAccountKeyScopes {
		keyScope[s] = true
	}
	for procedure := range serviceAccountProcedures {
		require.True(t, real[procedure], "serviceAccountProcedures[%q] names no rpc: remove it", procedure)
		scope, mapped := procedureScopes[procedure]
		require.True(t, mapped, "%s has no narrow scope, so no service-account key can reach it", procedure)
		require.True(t, keyScope[scope], "%s needs %s, which no service-account key holds", procedure, scope)
		require.False(t, explicitScopeProcedures[procedure], procedure)
	}
	for procedure, scope := range procedureScopes {
<<<<<<< HEAD
		if keyScope[scope] && serviceAccountServices[serviceOf(procedure)] {
			require.True(t, serviceAccountProcedures[procedure], "%s needs key scope %s but is not allowlisted", procedure, scope)
		}
	}
	for procedure := range serviceAccountProcedures {
		require.True(t, serviceAccountServices[serviceOf(procedure)], "%s is allowlisted outside the key-scoped services", procedure)
	}
}

// billing:read on an app key reaches Engine's usage read and nothing else:
// every other rpc it could reach (OrgUsageService, and any rpc mapped to
// billing:read) is refused person_required before its handler runs, even
// for a key holding billing:read.
func TestServiceAccountBillingReadReachesOnlyEngineUsage(t *testing.T) {
	rpcs := reliantRPCs(t)
	h := newSAHarness(t, rpcs)
	usage := map[string]bool{
		"/reliant.engine.v1.EngineUsageService/GetUsage":    true,
		"/reliant.engine.v1.EngineUsageService/ExportUsage": true,
	}
	var billingGated []rpc
	for _, r := range rpcs {
		if serviceOf(r.procedure) == "reliant.v1.OrgUsageService" || ScopeForProcedure(r.procedure) == fat.ScopeBillingRead {
			billingGated = append(billingGated, r)
		}
	}
	var others int
	for _, r := range billingGated {
		res := h.call(t, r, h.serviceAccount)
		if usage[r.procedure] {
			require.True(t, res.reached, "%s: %+v", r.procedure, res)
			require.Equal(t, reached{user: "svc-user-1", serviceAccount: true}, res.saw, r.procedure)
			delete(usage, r.procedure)
			continue
		}
		others++
		require.False(t, res.reached, "%s: a service account's billing:read reached it", r.procedure)
		require.Equal(t, connect.CodePermissionDenied, res.code, "%s: %+v", r.procedure, res)
		require.Equal(t, auth.ReasonPersonRequired, res.reason, "%s: %+v", r.procedure, res)
	}
	require.Empty(t, usage, "both Engine usage rpcs are billing:read-gated and were driven")
	require.Positive(t, others, "OrgUsageService's rpcs were driven too")
=======
		service := strings.Split(strings.TrimPrefix(procedure, "/reliant.v1."), "/")[0]
		if keyScope[scope] && (service == "RunService" || service == "TriggerService" || service == "InboxService") {
			require.True(t, serviceAccountProcedures[procedure], "%s needs key scope %s but is not allowlisted", procedure, scope)
		}
	}
>>>>>>> origin/main
}

// The human-only list never meets the allowlist, and names only rpcs and
// services that exist.
func TestHumanOnlyRPCsAreNeverAllowlisted(t *testing.T) {
	real := map[string]bool{}
	services := map[string]bool{}
	for _, r := range reliantRPCs(t) {
		real[r.procedure] = true
		services[strings.Split(strings.TrimPrefix(r.procedure, "/"), "/")[0]] = true
	}
	for _, s := range humanOnlyServices {
		require.True(t, services[s], "humanOnlyServices names %s, which does not exist", s)
		for procedure := range serviceAccountProcedures {
			require.False(t, strings.HasPrefix(procedure, "/"+s+"/"), "%s is human-only, but %s is allowlisted", s, procedure)
		}
	}
	for _, p := range humanOnlyProcedures {
		require.True(t, real[p], "humanOnlyProcedures names %s, which does not exist", p)
		require.False(t, serviceAccountProcedures[p], "%s is human-only, but allowlisted", p)
	}
}

// IsServiceAccount is false for every credential but a service account's
// access token.
func TestIsServiceAccountOnlyForAServiceAccountsToken(t *testing.T) {
	h := newSAHarness(t, nil)
	for name, tc := range map[string]struct {
		bearer string
		want   bool
	}{
		"service account": {bearer: h.serviceAccount, want: true},
		"person's token":  {bearer: h.person},
		"shared key":      {bearer: "sa-harness-shared-key"},
	} {
		ctx, _, err := h.interceptor.authenticateRequest(context.Background(),
			"/reliant.v1.RunService/GetRun", bearerHeader(tc.bearer))
		require.NoError(t, err, name)
		require.Equal(t, tc.want, auth.IsServiceAccount(ctx), name)
	}
	require.False(t, auth.IsServiceAccount(context.Background()))
}

// AuthenticateHTTP (the attachment bytes, the terminal's session cookie) is no
// Connect procedure, so no allowlist entry: a service account is refused.
func TestServiceAccountRefusedOnPlainHTTPRoutes(t *testing.T) {
	h := newSAHarness(t, nil)
	r := httptest.NewRequest(http.MethodGet, "/api/v2/attachments/a1/content", nil)
	r.Header.Set("Authorization", "Bearer "+h.serviceAccount)
	_, err := h.interceptor.AuthenticateHTTP(r)
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	reason, _ := svcerr.ReasonOf(err)
	if reason == "" {
		var ce *connect.Error
		require.True(t, errors.As(err, &ce))
		reason = ce.Meta().Get(svcerr.ReasonHeader)
	}
	require.Equal(t, auth.ReasonPersonRequired, reason)

	r.Header.Set("Authorization", "Bearer "+h.person)
	user, err := h.interceptor.AuthenticateHTTP(r)
	require.NoError(t, err)
	require.Equal(t, "person-1", user)
}
