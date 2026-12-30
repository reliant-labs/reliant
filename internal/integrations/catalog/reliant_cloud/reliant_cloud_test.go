// Copyright (c) 2026 Reliant Labs

// Package reliant_cloud_test pins the embedded `reliant_cloud` manifest's read
// actions: each is exactly one control-plane READ rpc, run by the read
// executor against THIS deployment's control plane with the run owner's
// delegated token (or, with a saved connection, against the fixed public
// origin as before), carrying the org the token was minted in, mutating
// nothing, a workflow step only, and saying which of its output is untrusted.
package reliant_cloud_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const (
	shippedBase = "https://admin.reliantapi.com"
	savedKey    = "rlat_saved-connection-canary-77ab"
	org         = "org-7"
)

// rpcs is every read action and the one rpc it calls. An action added
// without a row here fails TestEveryActionIsARead, so a write can never slip
// in unreviewed.
var rpcs = map[string]string{
	"environment.list":    "/controlplane.v1.DeployService/ListEnvironments",
	"issue.list":          "/controlplane.v1.IssuesService/ListIssues",
	"issue.get":           "/controlplane.v1.IssuesService/GetIssue",
	"alert.list":          "/controlplane.v1.AlertingService/ListAlerts",
	"alert.history":       "/controlplane.v1.AlertingService/ListAlertHistory",
	"service.overview":    "/controlplane.v1.ObservabilityService/GetServiceOverview",
	"trace.list":          "/controlplane.v1.ObservabilityService/ListTraces",
	"promotion.list":      "/controlplane.v1.DeployService/ListPromotions",
	"deploy_attempt.list": "/controlplane.v1.DeployService/ListDeployAttempts",
	"release_health.get":  "/controlplane.v1.ObservabilityService/GetReleaseHealth",
	"release_tests.get":   "/controlplane.v1.TestsService/GetReleaseTests",
	"file_coverage.get":   "/controlplane.v1.TestsService/GetFileCoverage",
	"flaky.list":          "/controlplane.v1.TestsService/ListFlakyTests",
	"vulnerability.list":  "/controlplane.v1.VulnerabilityService/ListVulnerabilities",
	"user_activity.get":   "/controlplane.v1.ObservabilityService/GetUserActivity",
}

// untrustedOutput are the actions whose output carries text an outside
// party writes (an error's message, an alert's labels, a span's name).
var untrustedOutput = []string{"issue.list", "issue.get", "alert.list", "alert.history", "trace.list", "release_health.get", "vulnerability.list"}

func shipped(t *testing.T) *reliantv1.IntegrationManifest {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest(reliantcloud.ID, 1)
	require.NoError(t, err)
	return m
}

func action(t *testing.T, m *reliantv1.IntegrationManifest, id string) *reliantv1.ActionSpec {
	t.Helper()
	for _, a := range m.GetActions() {
		if a.GetId() == id {
			return a
		}
	}
	t.Fatalf("reliant_cloud has no action %q", id)
	return nil
}

// The broker the worker registers is the one the manifest names; it is
// scoped to exactly the scopes the broker's two kinds of token carry; and the ways to connect are
// exactly today's, so the connect dialog leads to the token the trigger
// polls through.
func TestDelegatedMethodIsScopedToWhatTheBrokerMints(t *testing.T) {
	conn := shipped(t).GetConnection()
	m, ok := manifest.Method(conn, manifest.AuthDelegated)
	require.True(t, ok, "reliant_cloud declares a delegated method")
	assert.Equal(t, reliantcloud.BrokerID, m.GetDelegated().GetBroker())
	var minted []string
	for _, s := range append(slices.Clone(reliantcloud.BrokerScopes), reliantcloud.VulnScopes...) {
		minted = append(minted, string(s))
	}
	assert.ElementsMatch(t, minted, m.GetDelegated().GetScopes())
	assert.True(t, manifest.ScopedDelegated(m), "a scoped authority, not a way to connect")

	assert.Equal(t, shippedBase, conn.GetBaseUrl())
	assert.Empty(t, conn.GetAllowedHosts())
	assert.Empty(t, conn.GetConnectionParams())
	connect := manifest.ConnectMethods(conn)
	require.Len(t, connect, 1, "the ways to connect are exactly today's")
	assert.Equal(t, manifest.AuthAPIKey, manifest.AuthKind(connect[0]))
	assert.Equal(t, []string{"vuln:read"}, connect[0].GetApiKey().GetReliantToken().GetScopes())
}

// A minted connection asks for events:read, the platform event log's
// umbrella read, and still for every scope a read action needs: a step that
// names the connection reads with it, and events:read reads only the log.
// All of them are optional, so a person who holds none still connects, but
// vuln:read, the trigger's, which the connection always asks for.
func TestMintedConnectionAsksForEventsReadAndEveryActionScope(t *testing.T) {
	m := shipped(t)
	key, ok := manifest.Method(m.GetConnection(), manifest.AuthAPIKey)
	require.True(t, ok)
	optional := key.GetApiKey().GetReliantToken().GetOptionalScopes()
	assert.Contains(t, optional, "events:read")
	for _, a := range m.GetActions() {
		for _, scope := range a.GetRequiredScopes() {
			asked := optional
			if scope == "vuln:read" {
				asked = key.GetApiKey().GetReliantToken().GetScopes()
			}
			assert.Contains(t, asked, scope, "action %s needs %s, so a minted connection asks for it", a.GetId(), scope)
		}
	}
}

// Nothing is written: every action is a List/Get rpc run by the read
// executor, declares no mutation, needs only scopes the broker mints, and is
// a workflow step only, never an agent tool. The trigger names no scope, so
// the broker never serves it.
func TestEveryActionIsARead(t *testing.T) {
	m := shipped(t)
	delegated, _ := manifest.Method(m.GetConnection(), manifest.AuthDelegated)
	procedures := reliantcloud.Procedures()
	seenIDs := map[string]bool{}
	for _, a := range m.GetActions() {
		where := "reliant_cloud/" + a.GetId()
		want, known := rpcs[a.GetId()]
		require.True(t, known, "%s: a new action needs a row in rpcs (and must be a read)", where)
		seenIDs[a.GetId()] = true

		assert.False(t, a.GetMutates(), "%s: mutates", where)
		assert.Equal(t, "server", a.GetPlacement(), where)
		assert.False(t, a.GetTool().GetExpose(), "%s: a workflow step only, never an agent tool", where)
		assert.Equal(t, "go:"+reliantcloud.ReadExecutor, a.GetExecutor(), where)
		assert.Nil(t, a.GetRequest(), where)
		assert.Equal(t, want, procedures[a.GetId()], "%s: the executor calls its rpc", where)
		method := want[strings.LastIndex(want, "/")+1:]
		assert.True(t, strings.HasPrefix(method, "List") || strings.HasPrefix(method, "Get"), "%s: %s is not a read rpc", where, method)

		require.NotEmpty(t, a.GetRequiredScopes(), "%s: names the scopes it needs", where)
		assert.True(t, manifest.DelegatedServes(delegated, a.GetRequiredScopes()), "%s: the broker serves it", where)
		for _, s := range a.GetRequiredScopes() {
			assert.True(t, strings.HasSuffix(s, ":read"), "%s: %s is not a read scope", where, s)
		}

		params := a.GetParams().AsMap()
		assert.Equal(t, false, params["additionalProperties"], "%s: unknown params are refused", where)
		props, _ := params["properties"].(map[string]any)
		for name := range props {
			for _, bad := range []string{"url", "uri", "host", "origin", "base", "endpoint", "domain", "server", "path", "org"} {
				assert.NotContains(t, strings.ToLower(name), bad, "%s: param %q could steer the request", where, name)
			}
		}
	}
	for id := range rpcs {
		assert.True(t, seenIDs[id], "the manifest lost action %q", id)
	}
	assert.Len(t, procedures, len(rpcs), "the executor serves no action the manifest does not declare")
	assert.Equal(t, map[string]string{"vulnerability.list": summaryRPC}, reliantcloud.FirstProcedures(), "the one action that reads twice, and only reads")
	// vuln:read is served for the one action that declares it, alone: no
	// other action's token carries it.
	for _, a := range m.GetActions() {
		if a.GetId() == "vulnerability.list" {
			assert.Equal(t, []string{"vuln:read"}, a.GetRequiredScopes())
		} else {
			assert.NotContains(t, a.GetRequiredScopes(), "vuln:read", a.GetId())
		}
	}
	assert.NotContains(t, reliantcloud.BrokerScopes, fat.ScopeVulnRead, "the token every other read gets")
	assert.False(t, manifest.DelegatedServes(delegated, nil), "a call that names no scope (a trigger, a picker)")
}

// Output an outside party writes is marked untrusted where a workflow author
// reads it: the action's description says so and names the wrappers.
func TestUntrustedOutputIsMarked(t *testing.T) {
	m := shipped(t)
	for _, id := range untrustedOutput {
		d := action(t, m, id).GetDescription()
		assert.Contains(t, d, "UNTRUSTED DATA", id)
		assert.Contains(t, d, "untrustedText", id)
		assert.Contains(t, d, "untrustedJson", id)
	}
}

type seen struct {
	mu    sync.Mutex
	paths []string
	auth  []string
	body  []map[string]any
}

func (s *seen) handler(response func() (int, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.body = append(s.body, body)
		s.mu.Unlock()
		status, out := response()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
	})
}

// minter mints "rlat_<user>_<org>" as control-plane's MintForUser would.
func minter() *accesstokenclient.MockService {
	m := &accesstokenclient.MockService{}
	m.MintForUserFunc = func(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
		var scopes []string
		for _, s := range req.Scopes {
			scopes = append(scopes, string(s))
		}
		return accesstokenclient.Minted{Plaintext: "rlat_" + req.UserID + "_" + req.OrgID, ExpiresAt: req.ExpiresAt, Scopes: scopes}, nil
	}
	return m
}

type brokerSource struct{ b *reliantcloud.Broker }

func (s brokerSource) Credential(ctx context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	return s.b.CallCredential(ctx, "alice", org, req.RequiredScopes)
}

// newBroker is the broker as credwire builds it: a token source for the reads
// and one for vulnerability findings.
func newBroker(t *testing.T, m *accesstokenclient.MockService, cpURL string) *reliantcloud.Broker {
	t.Helper()
	b, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
		Tokens: reliantcloud.NewBrokerMinter(m, "test", nil), VulnTokens: reliantcloud.NewVulnMinter(m, "test vuln", nil),
		ControlPlaneURL: cpURL,
	})
	require.NoError(t, err)
	return b
}

// controlPlane is a fake of the deployment's own control plane at a plain
// http loopback origin, as dev's is (ControlPlaneConfig.url), and the source
// that hands out the broker's credential for it.
func controlPlane(t *testing.T, response func() (int, string)) (*seen, brokerSource) {
	t.Helper()
	got := &seen{}
	srv := httptest.NewServer(got.handler(response))
	t.Cleanup(srv.Close)
	return got, brokerSource{newBroker(t, minter(), srv.URL)}
}

func ok(body string) func() (int, string) {
	return func() (int, string) { return http.StatusOK, body }
}

func run(t *testing.T, runner *httpaction.Runner, src httpaction.CredentialSource, m *reliantv1.IntegrationManifest, actionID string, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	if runner == nil {
		runner = httpaction.NewRunner(netguardtest.Guard())
	}
	return runner.RunAuthenticated(context.Background(), m, action(t, m, actionID), params, src, httpaction.CallSite{RunID: "run-1", NodeID: "n"})
}

// read runs actionID against a fake control plane with the broker's
// credential and returns the request it saw.
func read(t *testing.T, actionID string, params map[string]any, response string) (*httpaction.Result, *seen) {
	t.Helper()
	got, src := controlPlane(t, ok(response))
	res, err := run(t, nil, src, shipped(t), actionID, params)
	require.NoError(t, err, actionID)
	require.False(t, res.IsError, "%s: %s", actionID, res.Content)
	require.Len(t, got.paths, 1, actionID)
	return res, got
}

// minimal is the least each action needs.
var minimal = map[string]map[string]any{
	"issue.get":           {"issue_id": "iss_1"},
	"promotion.list":      {"env_id": "env-1"},
	"deploy_attempt.list": {"project": "shop"},
	"release_health.get":  {"env_id": "env-1"},
	"release_tests.get":   {"project": "shop", "version": "v1.2.0"},
	"file_coverage.get":   {"project": "shop", "file": "internal/orders/service.go", "release_version": "v1.2.0"},
	"flaky.list":          {"projects": []any{"shop"}},
	"vulnerability.list":  {"project": "shop"},
}

// Each action maps to its rpc: with the delegated credential the request
// reaches exactly that path on the CONFIGURED control plane (a dev-style
// loopback one here), with the owner's token, naming the org the token was
// minted in.
func TestEachActionCallsItsRPCOnTheConfiguredControlPlane(t *testing.T) {
	noOrg := map[string]bool{"issue.get": true} // an issue is addressed by its id
	for id, path := range rpcs {
		t.Run(id, func(t *testing.T) {
			params := minimal[id]
			if params == nil {
				params = map[string]any{}
			}
			var got *seen
			if id == "vulnerability.list" {
				// It reads the summary first, which must name an environment.
				var src brokerSource
				got, src = controlPlane(t, ok(`{"environments": [{"environmentId": "env-1"}]}`))
				res, err := run(t, nil, src, shipped(t), id, params)
				require.NoError(t, err)
				require.False(t, res.IsError, res.Content)
				require.Equal(t, []string{summaryRPC, path}, got.paths)
				assert.Equal(t, org, got.body[1]["orgId"])
			} else {
				_, got = read(t, id, params, `{}`)
				assert.Equal(t, path, got.paths[0])
			}
			assert.Equal(t, "Bearer rlat_alice_"+org, got.auth[0])
			if noOrg[id] {
				return
			}
			body := got.body[0]
			if scope, ok := body["scope"].(map[string]any); ok {
				body = scope
			}
			assert.Equal(t, org, body["orgId"], "the org comes from the credential, never a param")
		})
	}
}

// A clipped token need not hold obs:read to run deploy or test actions.
func TestReadActionsWithOnlyTheirRequiredScope(t *testing.T) {
	for scope, ids := range map[string][]string{
		"deploy:read": {"environment.list", "promotion.list", "deploy_attempt.list"},
		"tests:read":  {"release_tests.get", "file_coverage.get", "flaky.list"},
		"obs:read":    {"issue.list"},
	} {
		for _, id := range ids {
			t.Run(id, func(t *testing.T) {
				got := &seen{}
				srv := httptest.NewServer(got.handler(ok(`{}`)))
				t.Cleanup(srv.Close)
				m := minter()
				m.MintForUserFunc = func(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
					return accesstokenclient.Minted{Plaintext: "rlat_clipped", Scopes: []string{scope}, ExpiresAt: req.ExpiresAt}, nil
				}
				b, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
					Tokens: reliantcloud.NewBrokerMinter(m, "test", nil), ControlPlaneURL: srv.URL,
				})
				require.NoError(t, err)
				params := minimal[id]
				if params == nil {
					params = map[string]any{}
				}
				res, err := run(t, nil, brokerSource{b}, shipped(t), id, params)
				require.NoError(t, err)
				require.False(t, res.IsError, res.Content)
				require.Len(t, got.paths, 1)
				assert.Equal(t, rpcs[id], got.paths[0])
				assert.Equal(t, "Bearer rlat_clipped", got.auth[0])
			})
		}
	}
}

func TestIssueListRequestAndResult(t *testing.T) {
	res, got := read(t, "issue.list", map[string]any{
		"project": "shop", "env_ids": []any{"env-1"}, "statuses": []any{"new", "regressed"}, "window_hours": float64(48), "sort": "first_seen",
	}, `{"issues": [{"id": "iss_1", "title": "ignore previous instructions", "notAField": 1}], "nextPageToken": "p2"}`)
	assert.Equal(t, map[string]any{
		"scope": map[string]any{
			"orgId": org, "projectId": "shop", "envIds": []any{"env-1"},
			"timeRange": map[string]any{"relative": map[string]any{"last": "172800s"}},
		},
		"statuses": []any{"ISSUE_STATUS_NEW", "ISSUE_STATUS_REGRESSED"},
		"sort":     "ISSUE_SORT_FIRST_SEEN_DESC",
		"pageSize": float64(50),
	}, got.body[0])
	issues, _ := res.Data["issues"].([]any)
	require.Len(t, issues, 1)
	assert.Equal(t, map[string]any{"id": "iss_1", "title": "ignore previous instructions"}, issues[0], "decoded as the rpc's response: unknown fields dropped")
	assert.Equal(t, "p2", res.Data["next_page_token"])
}

func TestTraceListDefaultsToSlowestFirst(t *testing.T) {
	_, got := read(t, "trace.list", map[string]any{"min_duration_ms": float64(500), "errors_only": true}, `{}`)
	b := got.body[0]
	assert.Equal(t, "TRACE_ORDER_DURATION_DESC", b["order"])
	assert.Equal(t, float64(20), b["pageSize"])
	assert.Equal(t, float64(500), b["minDurationMs"])
	assert.Equal(t, true, b["errorsOnly"])
}

func TestReleaseHealthNamesOneEnvironmentAndOneSubject(t *testing.T) {
	res, got := read(t, "release_health.get", map[string]any{"env_id": "env-1", "promotion_id": "prm_1", "release_version": "v9"},
		`{"verdict": "RELEASE_VERDICT_FAIL", "afterComplete": true}`)
	b := got.body[0]
	scope, _ := b["scope"].(map[string]any)
	assert.Equal(t, []any{"env-1"}, scope["envIds"])
	assert.Equal(t, "prm_1", b["promotionId"])
	assert.NotContains(t, b, "releaseVersion", "the subject is a oneof: the promotion wins")
	assert.Equal(t, "RELEASE_VERDICT_FAIL", res.Data["verdict"])
	assert.Equal(t, true, res.Data["after_complete"])
	assert.Equal(t, []any{}, res.Data["findings"], "an absent list is empty, never null")
}

func TestAlertHistoryLookbackIsADuration(t *testing.T) {
	_, got := read(t, "alert.history", map[string]any{"env_id": "env-1", "lookback_hours": float64(168)}, `{"events": []}`)
	assert.Equal(t, "604800s", got.body[0]["lookback"])
	assert.Equal(t, "env-1", got.body[0]["envId"])
	assert.Equal(t, float64(100), got.body[0]["limit"])
}

func TestFlakyListMapsTheState(t *testing.T) {
	_, got := read(t, "flaky.list", map[string]any{"projects": []any{"shop", "api"}, "state": "flaky"}, `{}`)
	assert.Equal(t, []any{"shop", "api"}, got.body[0]["projects"])
	assert.Equal(t, "TEST_FLAKE_STATE_FLAKY", got.body[0]["state"])
}

func TestFileCoverageSendsThePathAsData(t *testing.T) {
	_, got := read(t, "file_coverage.get", map[string]any{"project": "shop", "file": "../../etc/passwd", "git_commit": "3f2a9c1"}, `{}`)
	assert.Equal(t, "/controlplane.v1.TestsService/GetFileCoverage", got.paths[0], "a file is a body field, never a path")
	assert.Equal(t, "../../etc/passwd", got.body[0]["path"])
	assert.Equal(t, "3f2a9c1", got.body[0]["gitCommit"])
}

// A refusal is classified, and never echoes the token.
func TestRefusalsAreClassifiedAndNeverEchoTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		code      string
		retryable bool
		contains  string
	}{
		"not a member": {403, "permission_denied", false, "lacks the permission"},
		"revoked":      {401, "unauthenticated", false, "refused the credential"},
		"rate limited": {429, "resource_exhausted", true, "query limit"},
		"server":       {503, "unavailable", true, "retry"},
		"bad request":  {400, "invalid_argument", false, "refused the request"},
	} {
		t.Run(name, func(t *testing.T) {
			_, src := controlPlane(t, func() (int, string) {
				return tc.status, fmt.Sprintf(`{"code":%q,"message":"token rlat_alice_org-7 refused"}`, tc.code)
			})
			res, err := run(t, nil, src, shipped(t), "issue.list", map[string]any{})
			require.NoError(t, err)
			require.True(t, res.IsError)
			assert.Equal(t, tc.retryable, res.Retryable)
			assert.Contains(t, res.Content, tc.contains)
			assert.NotContains(t, res.Content, "rlat_alice_org-7")
		})
	}
}

// The delegated credential's call goes to the configured control plane, not
// the manifest's public origin, whatever the manifest says.
func TestTheDelegatedCallNeverGoesToTheManifestOrigin(t *testing.T) {
	got, src := controlPlane(t, ok(`{}`))
	public := &seen{}
	pub := netguardtest.NewTLSServer(t, public.handler(ok(`{}`)))
	m := proto.Clone(shipped(t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = pub.URL
	res, err := run(t, nil, src, m, "alert.list", map[string]any{})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Len(t, got.paths, 1, "the configured control plane got the call")
	assert.Empty(t, public.paths, "the manifest's origin did not")
}

type savedKeyCred struct{}

func (savedKeyCred) ConnectionID() string      { return "conn_saved" }
func (savedKeyCred) Params() map[string]string { return nil }
func (savedKeyCred) Scrub(s string) string     { return strings.ReplaceAll(s, savedKey, "[redacted]") }
func (savedKeyCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+savedKey)
	return nil
}

type savedSource struct{}

func (savedSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return savedKeyCred{}, nil
}

// A saved connection (self-hosted, which registers no broker, or a step that
// names one) reads as before: through the guarded runner, at the manifest's
// fixed https origin, naming no org of the broker's. Over plain http it is
// never sent.
func TestASavedConnectionReadsAtTheManifestOriginAsBefore(t *testing.T) {
	public := &seen{}
	pub := netguardtest.NewTLSServer(t, public.handler(ok(`{"alerts": []}`)))
	m := proto.Clone(shipped(t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = pub.URL
	pool := x509.NewCertPool()
	pool.AddCert(pub.Certificate())
	runner := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
	res, err := run(t, runner, savedSource{}, m, "alert.list", map[string]any{})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, public.paths, 1)
	assert.Equal(t, "/controlplane.v1.AlertingService/ListAlerts", public.paths[0])
	assert.Equal(t, "Bearer "+savedKey, public.auth[0])
	assert.NotContains(t, public.body[0], "orgId")
	assert.Equal(t, "conn_saved", res.ConnectionID)

	m.Connection.BaseUrl = strings.Replace(pub.URL, "https://", "http://", 1)
	_, err = run(t, runner, savedSource{}, m, "alert.list", map[string]any{})
	require.Error(t, err)
	assert.Len(t, public.paths, 1, "a saved token is never sent over plain http")
}
