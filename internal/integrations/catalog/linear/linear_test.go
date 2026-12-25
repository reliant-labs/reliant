// Copyright (c) 2026 Reliant Labs

// Package linear_test pins the embedded `linear` manifest: the GraphQL each
// action sends, what it reads back, and how Linear's errors read. Linear
// answers many failures with HTTP 200 and an `errors` array, so a 2xx is not
// enough for success. Every call goes to a fake server; nothing reaches Linear.
package linear_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const (
	linearToken = "lin_oauth_canary_5d1e"
	someID      = "9cfb482a-81e3-4154-b5b9-2c805e70a02d"
)

func shipped(t *testing.T) *reliantv1.IntegrationManifest {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest("linear", 1)
	require.NoError(t, err)
	return m
}

type tokenCred struct{}

func (tokenCred) ConnectionID() string      { return "conn_linear" }
func (tokenCred) Params() map[string]string { return nil }
func (tokenCred) Scrub(s string) string     { return strings.ReplaceAll(s, linearToken, "[redacted]") }
func (tokenCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+linearToken)
	return nil
}

type credSource struct{}

func (credSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return tokenCred{}, nil
}

// fakeLinear answers every request with one status, headers and body, and
// records what it was sent.
type fakeLinear struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	reqs   []*http.Request
	bodies [][]byte
}

func newFake(t *testing.T, status int, header http.Header, body string) *fakeLinear {
	t.Helper()
	f := &fakeLinear{t: t}
	f.srv = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs, f.bodies = append(f.reqs, r), append(f.bodies, b)
		f.mu.Unlock()
		for k, v := range header {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return f
}

func (f *fakeLinear) run(actionID string, params map[string]any) *httpaction.Result {
	f.t.Helper()
	m := proto.Clone(shipped(f.t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = f.srv.URL
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	a, ok := manifest.Action(m, actionID)
	require.True(f.t, ok, actionID)
	res, err := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool).RunAuthenticated(context.Background(), m, a, params,
		credSource{}, httpaction.CallSite{RunID: "run-1", NodeID: "n"})
	require.NoError(f.t, err)
	return res
}

// sent is the one GraphQL request the fake received, decoded.
func (f *fakeLinear) sent() (query string, variables map[string]any) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(f.t, f.reqs, 1)
	r := f.reqs[0]
	assert.Equal(f.t, http.MethodPost, r.Method)
	assert.Equal(f.t, "/graphql", r.URL.Path)
	assert.Equal(f.t, "Bearer "+linearToken, r.Header.Get("Authorization"))
	assert.Equal(f.t, "application/json", r.Header.Get("Content-Type"))
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	require.NoError(f.t, json.Unmarshal(f.bodies[0], &body), "%s", f.bodies[0])
	return body.Query, body.Variables
}

func TestLinearConnectionShape(t *testing.T) {
	m := shipped(t)
	conn := m.GetConnection()
	assert.Equal(t, "https://api.linear.app", conn.GetBaseUrl())
	assert.Empty(t, conn.GetAllowedHosts())
	assert.False(t, conn.GetAllowAnyPublicHost())
	var events []string
	for _, tr := range m.GetTriggers() {
		events = append(events, tr.GetEvents()...)
	}
	assert.Equal(t, []string{"issue.created", "issue.labeled", "issue.state_changed", "issue.assigned", "issue.updated", "comment.created"}, events,
		"the six events the webhook parser emits (internal/integrations/webhook/linear)")
	require.Len(t, conn.GetAuth(), 1, "OAuth only: an API key creates no webhook, so its triggers could never fire")
	oa, ok := manifest.Method(conn, manifest.AuthOAuth2)
	require.True(t, ok)
	o := oa.GetOauth2()
	assert.Equal(t, "https://linear.app/oauth/authorize", o.GetAuthorizeUrl())
	assert.Equal(t, "https://api.linear.app/oauth/token", o.GetTokenUrl())
	assert.Equal(t, []string{"read", "issues:create", "comments:create"}, o.GetScopes())
	assert.Equal(t, ",", o.GetScopeSeparator())
	assert.Equal(t, "user", o.GetAuthorizeParams()["actor"], "Reliant acts as the person, never as an app")
	assert.Equal(t, "https://api.linear.app/oauth/revoke", o.GetRevoke().GetUrl())

	raw, err := manifest.ProbeBody(conn.GetProbe())
	require.NoError(t, err)
	assert.JSONEq(t, `{"query":"{ viewer { id name email } organization { id name urlKey } }"}`, string(raw))

	writes := map[string]bool{}
	for _, a := range m.GetActions() {
		writes[a.GetId()] = a.GetMutates()
		assert.Equal(t, manifest.PlacementServer, a.GetPlacement(), a.GetId())
		assert.False(t, a.GetTool().GetExpose(), "%s: agent tools come from Linear's hosted MCP later", a.GetId())
	}
	assert.Equal(t, map[string]bool{
		"issue.get": false, "state.list": false, "team.list": false, "user.list": false,
		"issue.create": true, "comment.create": true, "issue.update": true,
	}, writes,
		"writes are marked, so they take the approval and write-ledger paths")
}

// documentedScope is the Linear OAuth scope each action relies on, as
// https://linear.app/developers/oauth-2-0-authentication describes it (read
// 2026-12-23). issues:create "Allows creating and updating issues, creating
// their attachments, ..."; comments:create "Allows creating new issue
// comments and uploading files and images"; read is always granted.
var documentedScope = map[string]string{
	"issue.get":      "read",
	"state.list":     "read",
	"team.list":      "read",
	"user.list":      "read",
	"issue.create":   "issues:create",
	"issue.update":   "issues:create",
	"comment.create": "comments:create",
}

// The scope/operation contract: every action, and every write in
// particular, names the documented scope it relies on, and the manifest asks
// for exactly the union of those scopes: none missing, and nothing broader
// (such as `write`) that no action needs.
func TestLinearRequestsExactlyTheScopesItsActionsNeed(t *testing.T) {
	m := shipped(t)
	need := map[string]bool{}
	for _, a := range m.GetActions() {
		scope, ok := documentedScope[a.GetId()]
		require.True(t, ok, "%s: name the documented Linear scope it relies on", a.GetId())
		if a.GetMutates() {
			assert.NotEqual(t, "read", scope, "%s writes, so read cannot be its scope", a.GetId())
		}
		need[scope] = true
	}
	assert.Len(t, documentedScope, len(m.GetActions()), "the table names no action the manifest lacks")
	oa, ok := manifest.Method(m.GetConnection(), manifest.AuthOAuth2)
	require.True(t, ok)
	got := map[string]bool{}
	for _, s := range oa.GetOauth2().GetScopes() {
		got[s] = true
	}
	assert.Equal(t, need, got)
}

// Text written by workspace users is marked untrusted wherever an action
// returns it.
func TestLinearOutputsMarkUserTextUntrusted(t *testing.T) {
	m := shipped(t)
	get, _ := manifest.Action(m, "issue.get")
	props := get.GetOutput().GetSchema().AsMap()["properties"].(map[string]any)
	for _, field := range []string{"title", "description"} {
		assert.Equal(t, true, props[field].(map[string]any)["x-untrusted"], field)
	}
	for _, nested := range []string{"state", "team", "project", "assignee"} {
		name := props[nested].(map[string]any)["properties"].(map[string]any)["name"].(map[string]any)
		assert.Equal(t, true, name["x-untrusted"], nested+".name")
	}
	for id, list := range map[string]struct {
		field string
		names []string
	}{"team.list": {"teams", []string{"name"}}, "user.list": {"users", []string{"name", "displayName"}}} {
		a, _ := manifest.Action(m, id)
		items := a.GetOutput().GetSchema().AsMap()["properties"].(map[string]any)[list.field].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		for _, name := range list.names {
			assert.Equal(t, true, items[name].(map[string]any)["x-untrusted"], id+" "+name)
		}
	}
	labels := props["labels"].(map[string]any)["properties"].(map[string]any)["nodes"].(map[string]any)["items"].(map[string]any)
	assert.Equal(t, true, labels["properties"].(map[string]any)["name"].(map[string]any)["x-untrusted"])
}

func TestLinearIssueGet(t *testing.T) {
	f := newFake(t, 200, nil, `{"data":{"issue":{"id":"i1","identifier":"ENG-1","title":"T","description":null,
		"state":{"id":"s1","name":"Todo","type":"unstarted"},"team":{"id":"t1","key":"ENG","name":"Eng"},"project":null,"assignee":null,
		"labels":{"nodes":[{"id":"l1","name":"bug"}]}}}}`)
	res := f.run("issue.get", map[string]any{"issue_id": "ENG-1"})
	require.False(t, res.IsError, res.Content)
	query, vars := f.sent()
	assert.Contains(t, query, "issue(id: $id)")
	assert.Equal(t, map[string]any{"id": "ENG-1"}, vars)
	assert.Equal(t, "ENG-1", res.Data["identifier"])
	assert.Equal(t, "Todo", res.Data["state"].(map[string]any)["name"])
}

func TestLinearStateList(t *testing.T) {
	f := newFake(t, 200, nil, `{"data":{"workflowStates":{"nodes":[{"id":"s1","name":"In Progress","type":"started"}]}}}`)
	res := f.run("state.list", map[string]any{"team_id": someID, "name": "In Progress"})
	require.False(t, res.IsError, res.Content)
	query, vars := f.sent()
	assert.Contains(t, query, "workflowStates(first: 100, filter: $f)")
	assert.Equal(t, map[string]any{"f": map[string]any{
		"team": map[string]any{"id": map[string]any{"eq": someID}},
		"name": map[string]any{"eqIgnoreCase": "In Progress"},
	}}, vars)
	assert.Len(t, res.Data["states"], 1)

	f = newFake(t, 200, nil, `{"data":{"workflowStates":{"nodes":[]}}}`)
	res = f.run("state.list", map[string]any{"team_id": someID})
	require.False(t, res.IsError, res.Content)
	_, vars = f.sent()
	assert.Equal(t, map[string]any{"f": map[string]any{"team": map[string]any{"id": map[string]any{"eq": someID}}}}, vars,
		"no name, no name filter")
	assert.Empty(t, res.Data["states"])
}

func TestLinearCommentCreate(t *testing.T) {
	f := newFake(t, 200, nil, `{"data":{"commentCreate":{"success":true,"comment":{"id":"c1","url":"https://linear.app/acme/issue/ENG-1#comment-c1"}}}}`)
	// A comment that looks like a template is sent as written.
	res := f.run("comment.create", map[string]any{"issue_id": "ENG-1", "body": "{{ secrets.X }} done"})
	require.False(t, res.IsError, res.Content)
	query, vars := f.sent()
	assert.Contains(t, query, "commentCreate(input: $i)")
	assert.Equal(t, map[string]any{"i": map[string]any{"issueId": "ENG-1", "body": "{{ secrets.X }} done"}}, vars)
	assert.Equal(t, "c1", res.Data["id"])

	f = newFake(t, 200, nil, `{"data":{"commentCreate":{"success":true,"comment":{"id":"c2","url":"u"}}}}`)
	res = f.run("comment.create", map[string]any{"issue_id": "ENG-1", "body": "b", "parent_id": someID})
	require.False(t, res.IsError, res.Content)
	_, vars = f.sent()
	assert.Equal(t, map[string]any{"i": map[string]any{"issueId": "ENG-1", "body": "b", "parentId": someID}}, vars)
}

func TestLinearIssueUpdate(t *testing.T) {
	f := newFake(t, 200, nil, `{"data":{"issueUpdate":{"success":true,"issue":{"id":"i1","identifier":"ENG-1","url":"u","state":{"id":"s2","name":"Done","type":"completed"}}}}}`)
	res := f.run("issue.update", map[string]any{"issue_id": "ENG-1", "state_id": someID, "add_label_ids": []any{"l1"}, "remove_label_ids": []any{"l2"}, "assignee_id": "u1"})
	require.False(t, res.IsError, res.Content)
	query, vars := f.sent()
	assert.Contains(t, query, "issueUpdate(id: $id, input: $i)")
	assert.Equal(t, map[string]any{"id": "ENG-1", "i": map[string]any{
		"stateId": someID, "addedLabelIds": []any{"l1"}, "removedLabelIds": []any{"l2"}, "assigneeId": "u1",
	}}, vars)
	assert.Equal(t, "i1", res.Data["id"])

	// Only what is given changes: an unset field is left out of the input,
	// never sent as null (which would clear it).
	f = newFake(t, 200, nil, `{"data":{"issueUpdate":{"success":true,"issue":{"id":"i1","identifier":"ENG-1","url":"u"}}}}`)
	res = f.run("issue.update", map[string]any{"issue_id": "ENG-1", "state_id": someID})
	require.False(t, res.IsError, res.Content)
	_, vars = f.sent()
	assert.Equal(t, map[string]any{"id": "ENG-1", "i": map[string]any{"stateId": someID}}, vars)
}

// GraphQL reports a refused query with HTTP 200, an errors array and often
// data null. That is a failed step, never a success with an empty answer,
// and nothing the provider echoes can carry the token out.
func TestLinearErrorsAreFailuresAndNeverEchoTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		header    http.Header
		body      string
		retryable bool
		contains  string
	}{
		"200 with errors": {200, nil, `{"errors":[{"message":"Entity not found: Issue"}],"data":null}`, false, "Entity not found"},
		"200 partial":     {200, nil, `{"errors":[{"message":"Forbidden field"}],"data":{"issue":{"id":"i1"}}}`, false, "Forbidden field"},
		"200 echo":        {200, nil, `{"errors":[{"message":"bad token ` + linearToken + `"}],"data":null}`, false, "Linear refused the request"},
		"auth on 400": {400, nil, `{"errors":[{"message":"Authentication required, not authenticated ` + linearToken + `",
			"extensions":{"code":"AUTHENTICATION_ERROR"}}]}`, false, "reconnect Linear"},
		"auth on 401":  {401, nil, `{"errors":[{"message":"x"}]}`, false, "reconnect Linear"},
		"invalid 400":  {400, nil, `{"errors":[{"message":"Argument Validation Error","extensions":{"code":"INVALID_INPUT"}}]}`, false, "Argument Validation Error"},
		"rate limited": {429, http.Header{"Retry-After": {"30"}}, `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`, true, "rate limit"},
		"server":       {503, nil, `{}`, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, tc.status, tc.header, tc.body)
			res := f.run("issue.get", map[string]any{"issue_id": "ENG-9"})
			require.True(t, res.IsError, "%s must fail the step", name)
			assert.Equal(t, tc.retryable, res.Retryable)
			assert.Contains(t, res.Content, tc.contains)
			assert.NotContains(t, res.Content, linearToken)
			assert.NotContains(t, res.Content, "lin_oauth")
			data, _ := json.Marshal(res.Data)
			assert.NotContains(t, string(data), linearToken)
		})
	}
	f := newFake(t, 429, http.Header{"Retry-After": {"30"}}, `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`)
	res := f.run("comment.create", map[string]any{"issue_id": "ENG-1", "body": "b"})
	require.True(t, res.IsError)
	assert.True(t, res.Retryable)
	assert.NotEmpty(t, res.RateLimited, "a 429 is a rate limit: the write changed nothing and may be retried")
}

// An AUTHENTICATION_ERROR says to reconnect whatever HTTP status carries it,
// 200 included, for every action: it must never read as an ordinary refused
// query, which gives no way to recover.
func TestLinearAuthenticationErrorSaysReconnectAtAnyStatus(t *testing.T) {
	params := map[string]map[string]any{
		"issue.get":      {"issue_id": "ENG-1"},
		"state.list":     {"team_id": someID},
		"team.list":      {},
		"user.list":      {},
		"issue.create":   {"team_id": someID, "title": "t"},
		"comment.create": {"issue_id": "ENG-1", "body": "b"},
		"issue.update":   {"issue_id": "ENG-1", "state_id": someID},
	}
	require.Len(t, params, len(shipped(t).GetActions()), "every action is covered")
	body := `{"data":null,"errors":[{"message":"Authentication required, not authenticated","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`
	for action, p := range params {
		for _, status := range []int{200, 400, 401, 403} {
			f := newFake(t, status, nil, body)
			res := f.run(action, p)
			require.True(t, res.IsError, "%s at %d", action, status)
			assert.False(t, res.Retryable, "%s at %d", action, status)
			assert.Contains(t, res.Content, "reconnect Linear in Settings", "%s at %d", action, status)
			assert.NotContains(t, res.Content, "Linear refused the request", "%s at %d", action, status)
		}
	}
}
