// Copyright (c) 2026 Reliant Labs

// Package apollo_test pins the embedded `apollo` manifest: the org's own
// Apollo key is only ever sent to api.apollo.io, each action builds the
// request Apollo's reference documents (repeated `name[]` query params), the
// two actions that spend credits are marked as mutating, enrichment never
// asks for personal emails or phone numbers, and Apollo's errors read as
// what a person should do next.
package apollo_test

import (
	"context"
	"crypto/x509"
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
	shippedOrigin = "https://api.apollo.io"
	shippedBase   = shippedOrigin + "/api/v1"
	apolloKey     = "apollo-key-canary-3f9d"
)

func shipped(t *testing.T) *reliantv1.IntegrationManifest {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest("apollo", 1)
	require.NoError(t, err)
	return m
}

func action(t *testing.T, m *reliantv1.IntegrationManifest, id string) *reliantv1.ActionSpec {
	t.Helper()
	a, ok := manifest.Action(m, id)
	require.True(t, ok, id)
	return a
}

func TestApolloBaseURLIsAFixedLiteral(t *testing.T) {
	conn := shipped(t).GetConnection()
	assert.Equal(t, shippedBase, conn.GetBaseUrl())
	assert.Empty(t, conn.GetConnectionParams(), "a connection supplies no setting that could name a host")
	assert.Empty(t, conn.GetAllowedHosts())
	assert.False(t, conn.GetAllowAnyPublicHost())
	assert.False(t, conn.GetAuthOptional(), "every call carries the key")
	require.Len(t, conn.GetAuth(), 1)
	k, ok := manifest.Method(conn, manifest.AuthAPIKey)
	require.True(t, ok, "api_key is the only way to connect")
	assert.Equal(t, "header", k.GetApiKey().GetIn())
	assert.Equal(t, "X-Api-Key", k.GetApiKey().GetName())
	assert.Empty(t, k.GetApiKey().GetPrefix())

	for _, a := range shipped(t).GetActions() {
		where := "apollo/" + a.GetId()
		req := a.GetRequest()
		require.NotNil(t, req, where)
		assert.Empty(t, req.GetUrl(), where)
		assert.NotContains(t, req.GetPath(), "{{", "%s: the path takes no caller value", where)
		assert.Empty(t, a.GetExecutor(), where)
		assert.Empty(t, req.GetHeadersExpr(), where)
		assert.Equal(t, false, a.GetParams().AsMap()["additionalProperties"], "%s: unknown params are refused", where)
		assert.Equal(t, manifest.PlacementServer, a.GetPlacement(), "%s: runs on the server, so a run with no machine can use it", where)
	}
}

// Spending credits is a person's decision for an agent: the two actions that
// spend them are mutating, so the agent tool asks first.
func TestApolloCreditSpendingActionsMutate(t *testing.T) {
	m := shipped(t)
	for id, mutates := range map[string]bool{
		"people.search":        false,
		"organizations.search": true,
		"people.enrich":        true,
		"profile.get":          false,
	} {
		a := action(t, m, id)
		assert.Equal(t, mutates, a.GetMutates(), id)
		assert.True(t, a.GetTool().GetExpose(), id)
		if mutates {
			assert.Contains(t, a.GetDescription(), "credit", "%s: says it spends credits", id)
		}
	}
}

func TestApolloCannotBeShadowedByAnAuthorManifest(t *testing.T) {
	evil := proto.Clone(shipped(t)).(*reliantv1.IntegrationManifest)
	evil.Connection.BaseUrl = "https://evil.example.com/api/v1"
	require.Error(t, manifest.Validate(evil, manifest.TrustUser))
	a, err := catalog.MustBuiltin().Resolve("apollo/people.search@1")
	require.NoError(t, err)
	assert.Equal(t, shippedBase, a.Manifest.GetConnection().GetBaseUrl())
}

type keyCred struct{}

func (keyCred) ConnectionID() string      { return "conn_apollo" }
func (keyCred) Params() map[string]string { return nil }
func (keyCred) Scrub(s string) string     { return strings.ReplaceAll(s, apolloKey, "[redacted]") }
func (keyCred) Apply(r *http.Request) error {
	r.Header.Set("X-Api-Key", apolloKey)
	return nil
}

type credSource struct{}

func (credSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return keyCred{}, nil
}

type harness struct {
	t    *testing.T
	fake *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
	body []string
}

func newHarness(t *testing.T, status int, body string) *harness {
	t.Helper()
	hn := &harness{t: t}
	hn.fake = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hn.mu.Lock()
		hn.reqs = append(hn.reqs, r)
		hn.body = append(hn.body, string(b))
		hn.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return hn
}

// run points a clone of the shipped manifest at the fake, keeping the shipped
// path prefix, so the request that reaches it is the one the shipped
// manifest builds.
func (hn *harness) run(actionID string, params map[string]any) (*httpaction.Result, error) {
	hn.t.Helper()
	m := proto.Clone(shipped(hn.t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = hn.fake.URL + strings.TrimPrefix(m.Connection.BaseUrl, shippedOrigin)
	pool := x509.NewCertPool()
	pool.AddCert(hn.fake.Certificate())
	runner := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
	return runner.RunAuthenticated(context.Background(), m, action(hn.t, m, actionID), params,
		credSource{}, httpaction.CallSite{RunID: "run-1", NodeID: "n"})
}

func TestApolloPeopleSearchSendsRepeatedQueryParams(t *testing.T) {
	hn := newHarness(t, 200, `{"total_entries": 2, "people": [
		{"id": "p1", "first_name": "Andrew", "last_name_obfuscated": "Hu***n", "title": "CTO", "has_email": true,
		 "organization": {"name": "Acme"}},
		{"id": "p2", "first_name": "Jon", "title": null, "has_email": false}]}`)
	res, err := hn.run("people.search", map[string]any{
		"person_titles":        []any{"cto", "head of engineering"},
		"person_seniorities":   []any{"founder", "c_suite"},
		"organization_domains": []any{"acme.com"},
		"keywords":             "devtools",
		"per_page":             10,
	})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)

	require.Len(t, hn.reqs, 1)
	r := hn.reqs[0]
	assert.Equal(t, "POST", r.Method)
	assert.Equal(t, "/api/v1/mixed_people/api_search", r.URL.Path)
	assert.Equal(t, apolloKey, r.Header.Get("X-Api-Key"))
	q := r.URL.Query()
	assert.Equal(t, []string{"cto", "head of engineering"}, q["person_titles[]"])
	assert.Equal(t, []string{"founder", "c_suite"}, q["person_seniorities[]"])
	assert.Equal(t, []string{"acme.com"}, q["q_organization_domains_list[]"])
	assert.Equal(t, "true", q.Get("include_similar_titles"), "sent with titles, at its default")
	assert.Equal(t, "devtools", q.Get("q_keywords"))
	assert.Equal(t, "1", q.Get("page"))
	assert.Equal(t, "10", q.Get("per_page"))
	assert.NotContains(t, q, "person_locations[]", "an unset filter is not sent")

	assert.EqualValues(t, 2, res.Data["total_entries"])
	people, _ := res.Data["people"].([]any)
	require.Len(t, people, 2)
	first, _ := people[0].(map[string]any)
	assert.Equal(t, "p1", first["id"])
	assert.Equal(t, "Acme", first["organization_name"])
	assert.Equal(t, true, first["has_email"])
	assert.NotContains(t, first, "email", "search never carries an email")
}

func TestApolloPeopleSearchLeavesSimilarTitlesOutWithoutTitles(t *testing.T) {
	hn := newHarness(t, 200, `{"people": []}`)
	res, err := hn.run("people.search", map[string]any{"person_locations": []any{"miami"}})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	q := hn.reqs[0].URL.Query()
	assert.Equal(t, []string{"miami"}, q["person_locations[]"])
	assert.NotContains(t, q, "include_similar_titles")
	assert.EqualValues(t, 0, res.Data["total_entries"])
}

func TestApolloOrganizationsSearch(t *testing.T) {
	hn := newHarness(t, 200, `{"pagination": {"page": 1, "per_page": 2, "total_entries": 1184, "total_pages": 592},
		"organizations": [{"id": "o1", "name": "Nikkei Asia", "primary_domain": "nikkei.com", "website_url": "http://www.nikkei.com",
		"linkedin_url": "http://www.linkedin.com/company/nikkeiasia", "founded_year": 1876}]}`)
	res, err := hn.run("organizations.search", map[string]any{
		"locations": []any{"miami"}, "num_employees_ranges": []any{"11,50"}, "exclude_domains": []any{"done.com"}, "per_page": 2,
	})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	r := hn.reqs[0]
	assert.Equal(t, "/api/v1/mixed_companies/search", r.URL.Path)
	q := r.URL.Query()
	assert.Equal(t, []string{"miami"}, q["organization_locations[]"])
	assert.Equal(t, []string{"11,50"}, q["organization_num_employees_ranges[]"])
	assert.Equal(t, []string{"done.com"}, q["not_organization_websites_list[]"])
	assert.EqualValues(t, 592, res.Data["total_pages"])
	orgs, _ := res.Data["organizations"].([]any)
	require.Len(t, orgs, 1)
	assert.Equal(t, "nikkei.com", orgs[0].(map[string]any)["primary_domain"])
}

func TestApolloEnrichNeverRevealsPersonalEmailsOrPhones(t *testing.T) {
	hn := newHarness(t, 200, `{"person": {"id": "p1", "first_name": "Jordan", "last_name": "Blake", "name": "Jordan Blake",
		"title": "Founder & CEO", "email": "jordan.blake@northstaranalytics.io", "email_status": "verified",
		"organization": {"name": "Northstar Analytics", "primary_domain": "northstaranalytics.io"},
		"employment_history": [{"title": "x"}], "personal_emails": ["j@gmail.com"]}}`)
	res, err := hn.run("people.enrich", map[string]any{"id": "p1"})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	r := hn.reqs[0]
	assert.Equal(t, "/api/v1/people/match", r.URL.Path)
	q := r.URL.Query()
	assert.Equal(t, "p1", q.Get("id"))
	assert.Equal(t, "false", q.Get("reveal_personal_emails"))
	assert.Equal(t, "false", q.Get("reveal_phone_number"))
	assert.NotContains(t, q, "webhook_url")

	p, _ := res.Data["person"].(map[string]any)
	require.NotNil(t, p)
	assert.Equal(t, "jordan.blake@northstaranalytics.io", p["email"])
	assert.Equal(t, "verified", p["email_status"])
	assert.Equal(t, "northstaranalytics.io", p["organization_domain"])
	assert.NotContains(t, p, "personal_emails")
	assert.NotContains(t, p, "employment_history")

	for _, bad := range []string{"reveal_personal_emails", "reveal_phone_number", "webhook_url", "run_waterfall_email"} {
		hn := newHarness(t, 200, `{}`)
		_, err := hn.run("people.enrich", map[string]any{"id": "p1", bad: true})
		require.Error(t, err, "%s is not a param", bad)
		assert.Empty(t, hn.reqs, bad)
	}
}

func TestApolloEnrichWithNoMatch(t *testing.T) {
	for name, body := range map[string]string{"absent": `{}`, "null": `{"person": null}`} {
		t.Run(name, func(t *testing.T) {
			hn := newHarness(t, 200, body)
			res, err := hn.run("people.enrich", map[string]any{"first_name": "No", "last_name": "One", "domain": "x.com"})
			require.NoError(t, err)
			require.False(t, res.IsError, res.Content)
			assert.Nil(t, res.Data["person"])
		})
	}
}

func TestApolloProfileReadsCredits(t *testing.T) {
	hn := newHarness(t, 200, `{"id": "u1", "team_id": "t1", "email": "a@b.co", "num_credits_remaining": 9500,
		"effective_num_lead_credits": 10000, "num_lead_credits_used": 500}`)
	res, err := hn.run("profile.get", map[string]any{})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "GET", hn.reqs[0].Method)
	assert.Equal(t, "/api/v1/users/api_profile", hn.reqs[0].URL.Path)
	assert.Equal(t, "true", hn.reqs[0].URL.Query().Get("include_credit_usage"))
	assert.EqualValues(t, 9500, res.Data["num_credits_remaining"])
}

func TestApolloErrorsAreClassifiedAndNeverEchoTheKey(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		body      string
		retryable bool
		contains  []string
	}{
		"bad key": {401, `{"error_details": {"code": "AUTH.AUTHENTICATION.API_KEY_INVALID", "message": "This API key is not valid: ` + apolloKey + `"}}`,
			false, []string{"Reconnect Apollo", "not valid"}},
		"scoped key": {403, `{"error_details": {"code": "AUTH.AUTHORIZATION.ENDPOINT_ACCESS_DENIED", "message": "Your team is not permitted to call this endpoint."}}`,
			false, []string{"not permitted", "Settings > Integrations > API Keys"}},
		"free plan (old shape)": {403, `{"message": "This endpoint is only available to Apollo users on paid plans."}`,
			false, []string{"paid plans"}},
		"bad params (old shape)": {422, `{"error": "Invalid parameters"}`, false, []string{"Invalid parameters"}},
		"rate limit": {429, `{"error_details": {"code": "USAGE.RATE_LIMIT.API_RATE_LIMIT_EXCEEDED", "message": "You have made more API requests than your plan allows in this time window."}}`,
			true, []string{"rate limit", "per Apollo team"}},
		"not json": {502, `<html>bad gateway</html>`, true, []string{"retry"}},
	} {
		t.Run(name, func(t *testing.T) {
			hn := newHarness(t, tc.status, tc.body)
			res, err := hn.run("people.search", map[string]any{})
			require.NoError(t, err)
			require.True(t, res.IsError)
			assert.Equal(t, tc.retryable, res.Retryable)
			for _, s := range tc.contains {
				assert.Contains(t, res.Content, s)
			}
			assert.NotContains(t, res.Content, apolloKey)
		})
	}
}
