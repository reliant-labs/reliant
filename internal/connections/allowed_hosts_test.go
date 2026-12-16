// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/vault"
)

// pinnedSvc is an any-host integration that requires allowed hosts, like the
// catalog's generic http one.
const pinnedSvc = `
id: pinsvc
version: 1
display_name: Pinned Svc
connection:
  allow_any_public_host: true
  requires_allowed_hosts: true
  auth_optional: true
  auth:
    - api_key: {}
    - basic: {}
actions:
  - id: request
    placement: server
    params: { type: object, properties: { url: { type: string } } }
    request: { method: GET, url: "{{ params.url }}" }
`

const secretCanary = "pinned-key-canary-7731"

func pinnedEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	providers, err := connections.ProvidersFromCatalog(testManifests(t, pinnedSvc), connections.OAuthClientsFromEnv(oauthEnv(nil)))
	require.NoError(t, err)
	e.providers = providers
	e.tokens = connections.NewTokenSource(e.store, e.vault, providers, redirectingDoer{target: e.gh.srv})
	e.svc = connections.NewService(e.store, e.vault, providers, e.tokens, e.broker, redirectingDoer{target: e.gh.srv})
	e.resolver = connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: e.tokens})
	return e
}

func (e *env) createPinned(userID, name string, hosts ...string) (*core.Connection, error) {
	return e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: userID, IntegrationID: "pinsvc", Name: name, Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": secretCanary}, AllowedHosts: hosts,
	})
}

// resolvePinned resolves a pinned connection for its owner. A grants-mode row
// is refused by every door until the grant check exists, so the row is first
// put in owner mode by hand (its host list untouched), the documented
// fix-forward; what is under test is the host list.
func (e *env) resolvePinned(userID, connID string) (*connections.Resolved, error) {
	e.t.Helper()
	_, err := e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, connID)
	require.NoError(e.t, err)
	return e.resolveGrantsMode(userID, connID)
}

// resolveGrantsMode resolves a connection as it is.
func (e *env) resolveGrantsMode(userID, connID string) (*connections.Resolved, error) {
	return e.resolver.ForCall(context.Background(), serverCall(e.newRun(userID)), connections.Ref{ConnectionID: connID})
}

func mustReq(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	require.NoError(t, err)
	return req
}

func TestCreateAPIKey_RequiredHostsAreNormalizedAndSwitchOnGrants(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "pinned", "API.Example.COM.", "b.example.com", "api.example.com")
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com", "b.example.com"}, conn.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, conn.AccessMode)

	got, err := e.svc.Get(context.Background(), "alice", conn.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com", "b.example.com"}, got.AllowedHosts, "reads return the hosts")
	assert.Equal(t, core.ConnectionAccessGrants, got.AccessMode)
}

func TestCreateAPIKey_RequiredHostsAreRequiredAndValidated(t *testing.T) {
	e := pinnedEnv(t)
	for name, hosts := range map[string][]string{
		"ip":           {"127.0.0.1"},
		"wildcard":     {"*.example.com"},
		"port":         {"api.example.com:8443"},
		"scheme":       {"https://api.example.com"},
		"public sufx":  {"com"},
		"single label": {"intranet"},
		"too many":     manyHosts(21),
		"a secret":     {secretCanary},
	} {
		_, err := e.createPinned("alice", "n", hosts...)
		require.Error(t, err, name)
		assert.Equal(t, connections.CodeInvalidArgument, connections.CodeOf(err), name)
		assert.NotContains(t, err.Error(), secretCanary, name)
	}
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connections`), "nothing was stored")
}

// A create with no hosts is the request clients older than allowed_hosts send
// (semver v1: it keeps working). It makes a legacy connection, owner mode with
// no list, used as such a connection always was; once the unpinned deadline
// has passed it is refused, since that connection could no longer be used.
func TestCreateAPIKey_WithoutHostsIsTheDeprecatedLegacyShape(t *testing.T) {
	e := pinnedEnv(t)
	e.svc.WithOrgConnections(true)
	for name, hosts := range map[string][]string{"none": nil, "empty": {}} {
		conn, err := e.createPinned("alice", "legacy "+name, hosts...)
		require.NoError(t, err, name)
		assert.Nil(t, conn.AllowedHosts, name)
		assert.Equal(t, core.ConnectionAccessOwner, conn.AccessMode, name)

		got, err := e.resolveGrantsMode("alice", conn.ID)
		require.NoError(t, err, "%s: an owner-mode legacy connection resolves", name)
		req := mustReq(t, "https://api.example.com/x")
		require.NoError(t, got.Apply(req), name)
		assert.Equal(t, "Bearer "+secretCanary, req.Header.Get("Authorization"), name)
	}

	org, err := e.svc.CreateAPIKey(asIn(acme), connections.CreateAPIKeyParams{
		UserID: "ada", OrgID: "org-1", IntegrationID: "pinsvc", Name: "org legacy", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": secretCanary},
	})
	require.NoError(t, err, "an org connection keeps the old shape too")
	assert.Nil(t, org.AllowedHosts)

	connections.SetServiceUnpinnedRefuseAfter(e.svc, "2100-01-01T00:00:00Z")
	_, err = e.createPinned("alice", "before the date")
	require.NoError(t, err, "a scheduled date in the future still creates")

	before := e.count(`SELECT count(*) FROM connections`)
	for _, deadline := range []string{"2000-01-01T00:00:00Z", "not a date"} {
		connections.SetServiceUnpinnedRefuseAfter(e.svc, deadline)
		_, err = e.createPinned("alice", "after the date")
		require.Error(t, err, deadline)
		assert.Equal(t, connections.CodeInvalidArgument, connections.CodeOf(err), deadline)
		var ce *connections.Error
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, connections.ReasonUnpinnedExpired, ce.Reason, deadline)
		assert.Contains(t, ce.Message, "needs allowed_hosts", deadline)
		_, err = e.createPinned("alice", "pinned, deadline "+deadline, "api.example.com")
		require.NoError(t, err, "%s: a create with hosts is never judged by the date", deadline)
	}
	assert.Equal(t, before+2, e.count(`SELECT count(*) FROM connections`), "only the pinned creates were stored")
}

func manyHosts(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "h" + strings.Repeat("a", i+1) + ".example.com"
	}
	return out
}

func TestCreateAPIKey_HostsRefusedWhereTheCatalogNamesThem(t *testing.T) {
	e := pinnedEnv(t)
	_, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "github", Name: "gh", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": "k"}, AllowedHosts: []string{"api.example.com"},
	})
	require.Error(t, err)
	assert.Equal(t, connections.CodeInvalidArgument, connections.CodeOf(err))

	// An integration that does not require hosts still creates without them,
	// as owner-mode with no list.
	conn, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "github", Name: "gh", Kind: connections.APIKeyKindAPIKey, Fields: map[string]string{"api_key": "k"},
	})
	require.NoError(t, err)
	assert.Nil(t, conn.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessOwner, conn.AccessMode)
}

func TestCreateAPIKey_BasicAndOrgConnectionsCanBePinned(t *testing.T) {
	e := pinnedEnv(t)
	e.svc.WithOrgConnections(true)
	ctx := asIn(acme)

	org, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "ada", OrgID: "org-1", IntegrationID: "pinsvc", Name: "org pinned", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": secretCanary}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)
	assert.Equal(t, core.OrgConnectionOwner("org-1"), org.Owner())
	assert.Equal(t, []string{"api.example.com"}, org.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, org.AccessMode)

	basic, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "pinsvc", Name: "basic", Kind: connections.APIKeyKindBasic,
		Fields: map[string]string{"username": "u", "password": "p"}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com"}, basic.AllowedHosts)
}

func TestListIntegrations_ExposesRequiresAllowedHosts(t *testing.T) {
	e := pinnedEnv(t)
	got := map[string]bool{}
	for _, in := range e.svc.ListIntegrations() {
		got[in.ID] = in.RequiresAllowedHosts
	}
	assert.True(t, got["pinsvc"])
	assert.False(t, got["github"])
}

// The host list and mode are the ones the connection was created with, however
// the connection is later changed through the service.
func TestPinnedConnection_HostsSurviveRenameAndARefusedDefault(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	_, err = e.svc.Rename(ctx, "alice", conn.ID, "renamed")
	require.NoError(t, err)
	_, err = e.svc.SetDefault(ctx, "alice", conn.ID)
	require.Error(t, err, "a pinned connection is never chosen as the default")
	got, err := e.svc.Get(ctx, "alice", conn.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com"}, got.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, got.AccessMode)
}

func TestApply_PinnedConnectionRefusesEveryOtherDestination(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "Attio", "api.example.com")
	require.NoError(t, err)
	got, err := e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)

	allowed := []string{
		"https://api.example.com/v2/x",
		"https://API.Example.com/v2/x",
		"https://api.example.com:443/v2/x",
		"https://api.example.com./v2/x",
	}
	for _, raw := range allowed {
		req := mustReq(t, raw)
		require.NoError(t, got.Apply(req), raw)
		assert.Equal(t, "Bearer "+secretCanary, req.Header.Get("Authorization"), raw)
	}

	refused := map[string]string{
		"other host":       "https://api.evil.example.net/x",
		"subdomain":        "https://x.api.example.com/x",
		"parent":           "https://example.com/x",
		"suffix trick":     "https://api.example.com.evil.example.net/x",
		"other port":       "https://api.example.com:8443/x",
		"http":             "http://api.example.com/x",
		"userinfo":         "https://user:pw@api.example.com/x",
		"userinfo at evil": "https://api.example.com@evil.example.net/x",
		"ip":               "https://203.0.113.9/x",
		"ipv6":             "https://[2001:db8::1]/x",
		"ipv6 zone":        "https://[fe80::1%25eth0]/x",
		"percent dot":      "https://api%2eexample.com/x",
		"cyrillic":         "https://аpi.example.com/x",
		"punycode lookalk": "https://xn--pi-7cd.example.com/x",
	}
	for name, raw := range refused {
		u, perr := url.Parse(raw)
		if perr != nil {
			continue // the transport could not send it either
		}
		req := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}
		err := got.Apply(req)
		require.Error(t, err, name)
		assert.Empty(t, req.Header.Get("Authorization"), "%s: no credential was written", name)
		assert.NotContains(t, err.Error(), secretCanary, name)
	}
}

func TestApply_HostHeaderMustMatchTheURL(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	got, err := e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)

	req := mustReq(t, "https://api.example.com/x")
	req.Host = "evil.example.net"
	require.Error(t, got.Apply(req))
	assert.Empty(t, req.Header.Get("Authorization"))

	req = mustReq(t, "https://api.example.com/x")
	req.Host = "API.example.com"
	require.NoError(t, got.Apply(req), "the same host in another case is the same host")
}

func TestApply_RefusalIsTypedAndValueFree(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "Attio", "api.example.com", "b.example.com")
	require.NoError(t, err)
	got, err := e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)

	err = got.Apply(mustReq(t, "https://api.evil.example.net:8443/p?q=1"))
	var refused *connections.HostRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, conn.ID, refused.ConnectionID)
	assert.Equal(t, "api.evil.example.net", refused.Host, "the host only: no port, path or query")
	assert.Equal(t, `connection "Attio" may only be sent to api.example.com, b.example.com; refused api.evil.example.net`, err.Error())
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	var ce *connections.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, ce.Reason)
	assert.NotContains(t, err.Error(), secretCanary)

	// A raw-Unicode URL host is never matched; the message says how it is spelled.
	u := &url.URL{Scheme: "https", Host: "bücher.example"}
	err = got.Apply(&http.Request{URL: u, Header: http.Header{}})
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, err.Error(), "xn--bcher-kva.example")
}

func TestAllowsURL_IsTheSameRuleAsApply(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	got, err := e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)
	for raw, ok := range map[string]bool{
		"https://api.example.com/next?page=2": true,
		"https://api.example.com:8443/x":      false,
		"https://other.example.com/x":         false,
		"http://api.example.com/x":            false,
	} {
		u, perr := url.Parse(raw)
		require.NoError(t, perr)
		if ok {
			require.NoError(t, got.AllowsURL(u), raw)
		} else {
			require.Error(t, got.AllowsURL(u), raw)
		}
	}
	require.Error(t, got.AllowsURL(nil))
}

// A connection of an integration with a catalog host list keeps being pinned
// to that list; a stored list never widens it.
func TestApply_CatalogHostsStillHoldWithoutAList(t *testing.T) {
	e := newEnv(t)
	conn := e.connect("alice", "gh")
	got, err := e.resolver.ForCall(context.Background(), serverCall(e.newRun("alice")), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	require.NoError(t, got.Apply(mustReq(t, "https://api.github.com/user")))
	require.Error(t, got.Apply(mustReq(t, "https://evil.example.net/user")))
	req := mustReq(t, "https://api.github.com/user")
	req.Host = "evil.example.net"
	require.Error(t, got.Apply(req), "a Host header that names another site is refused for every credential")
}

// unpin makes the row look like one saved before the integration required
// hosts: no list, owner mode.
func (e *env) unpin(connID string) {
	e.t.Helper()
	e.resealPlain(connID)
	_, err := e.raw.Exec(`UPDATE connections SET allowed_hosts = NULL, access_mode = 'owner' WHERE id = $1`, connID)
	require.NoError(e.t, err)
}

// resealPlain re-seals a pinned connection's secrets with the plain AAD, as a
// row saved before hosts existed has them, so that clearing its host list
// afterwards leaves a row that still opens.
func (e *env) resealPlain(connID string) {
	e.t.Helper()
	ctx := context.Background()
	var userID string
	require.NoError(e.t, e.raw.QueryRow(`SELECT user_id FROM connections WHERE id = $1`, connID).Scan(&userID))
	conn, err := e.store.GetConnection(ctx, userID, connID)
	require.NoError(e.t, err)
	secrets, err := e.store.GetOwnedSecrets(ctx, conn.Owner(), connID)
	require.NoError(e.t, err)
	tenant := vault.UserTenant(userID)
	for field, sec := range secrets {
		plain, err := e.vault.Open(ctx, tenant, sec.Ciphertext, connections.PinnedSecretAAD(connID, field, conn.AllowedHosts))
		require.NoError(e.t, err)
		ct, err := e.vault.Seal(ctx, tenant, plain, connections.SecretAAD(connID, field))
		require.NoError(e.t, err)
		_, err = e.raw.Exec(`UPDATE connection_secrets SET ciphertext = $1 WHERE connection_id = $2 AND field = $3`, ct, connID, field)
		require.NoError(e.t, err)
	}
}

// legacyEnv is an env with one legacy connection (no hosts, owner mode), a
// resolver whose deadline is deadline and whose clock reads *now.
func legacyEnv(t *testing.T, deadline string, now *time.Time) (*env, *core.Connection) {
	t.Helper()
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "legacy", "api.example.com")
	require.NoError(t, err)
	e.unpin(conn.ID)
	connections.SetUnpinnedRefuseAfter(e.resolver, deadline)
	connections.SetResolverClock(e.resolver, func() time.Time { return *now })
	return e, conn
}

func requireUnpinnedExpired(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	var ce *connections.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, connections.ReasonUnpinnedExpired, ce.Reason)
	assert.Equal(t, "unpinned_expired", ce.Reason)
	assert.Equal(t, "this connection has no allowed hosts; create a new one with allowed hosts", ce.Message)
}

// The deadline ships unset: legacy connections are counted and logged and
// never refused, so a slip in Phase 1 cannot cut anyone off on a date nobody
// announced.
func TestLegacyUnpinned_NotScheduledByDefault(t *testing.T) {
	require.Equal(t, "", connections.UnpinnedRefuseAfter, "the date is set by the last Phase 1 PR")
	for _, now := range []time.Time{
		time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC),
		time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		now := now
		e, conn := legacyEnv(t, connections.UnpinnedRefuseAfter, &now)
		got, err := e.resolvePinned("alice", conn.ID)
		require.NoError(t, err, "empty means never refuse, at %s", now)
		req := mustReq(t, "https://anywhere.example.org/x")
		require.NoError(t, got.Apply(req), "as before: any host for Apply, the runner's start-host pin guards the rest")
		assert.Equal(t, "Bearer "+secretCanary, req.Header.Get("Authorization"))
		require.Error(t, got.Apply(mustReq(t, "http://anywhere.example.org/x")), "still https only")
	}
}

func TestLegacyUnpinned_ScheduledAndInTheFutureStillWorks(t *testing.T) {
	deadline := "2027-03-01T00:00:00Z"
	now := time.Date(2027, 2, 28, 23, 59, 59, 0, time.UTC)
	e, conn := legacyEnv(t, deadline, &now)

	got, err := e.resolvePinned("alice", conn.ID)
	require.NoError(t, err, "before the date it still works")
	req := mustReq(t, "https://anywhere.example.org/x")
	require.NoError(t, got.Apply(req))
	assert.Equal(t, "Bearer "+secretCanary, req.Header.Get("Authorization"))

	// A pinned connection is unaffected by the date, before and after it.
	pinned, err := e.createPinned("alice", "new", "api.example.com")
	require.NoError(t, err)
	now = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err = e.resolvePinned("alice", pinned.ID)
	require.NoError(t, err)
}

func TestLegacyUnpinned_ScheduledAndPastIsRefused(t *testing.T) {
	deadline := "2027-03-01T00:00:00Z"
	now := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	e, conn := legacyEnv(t, deadline, &now)

	_, err := e.resolvePinned("alice", conn.ID)
	requireUnpinnedExpired(t, err)
	assert.NotContains(t, err.Error(), secretCanary)
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = 'used'`, conn.ID), "a refused use is not a use")

	now = now.Add(365 * 24 * time.Hour)
	_, err = e.resolvePinned("alice", conn.ID)
	requireUnpinnedExpired(t, err)

	// One second before, the same row works.
	now = time.Date(2027, 2, 28, 23, 59, 59, 0, time.UTC)
	_, err = e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)
}

// A deadline that is set but cannot be read fails closed.
func TestLegacyUnpinned_MalformedDeadlineRefuses(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for _, deadline := range []string{"soon", "2027-01-20", "2027-01-20 00:00:00", "  "} {
		e, conn := legacyEnv(t, deadline, &now)
		_, err := e.resolvePinned("alice", conn.ID)
		requireUnpinnedExpired(t, err)
		assert.NotContains(t, err.Error(), deadline, "the damaged value is not echoed")
	}
}

func TestLegacyUnpinned_OtherIntegrationsAreNeverRefused(t *testing.T) {
	e := newEnv(t)
	conn := e.connect("alice", "gh")
	connections.SetResolverClock(e.resolver, func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) })
	_, err := e.resolver.ForCall(context.Background(), serverCall(e.newRun("alice")), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
}

// Whether or not a date is set, a use of a legacy connection is counted and
// warned about, and neither carries a value.
func TestLegacyUnpinned_WarnsWhetherOrNotADateIsSet(t *testing.T) {
	for name, deadline := range map[string]string{"unset": "", "future": "2027-03-01T00:00:00Z"} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
			e, conn := legacyEnv(t, deadline, &now)
			_, err := e.resolvePinned("alice", conn.ID)
			require.NoError(t, err)

			out := logs.String()
			require.Contains(t, out, "connection without allowed hosts used")
			require.Contains(t, out, conn.ID)
			assert.NotContains(t, out, secretCanary)
			if deadline == "" {
				assert.Contains(t, out, "no refusal date is set yet")
				assert.NotContains(t, out, "stops working")
			} else {
				assert.Contains(t, out, "it stops working after "+deadline)
			}
		})
	}
}

func TestLegacyUnpinned_UseIsCountedWithoutAValue(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	connections.ResetUnpinnedMeter()
	t.Cleanup(connections.ResetUnpinnedMeter)
	count := func() int64 {
		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &rm))
		var n int64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "connections.unpinned_use" {
					for _, dp := range sum.DataPoints {
						n += dp.Value
					}
				}
			}
		}
		return n
	}

	e := pinnedEnv(t)
	legacy, err := e.createPinned("alice", "legacy", "api.example.com")
	require.NoError(t, err)
	pinned, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	e.unpin(legacy.ID)
	connections.SetResolverClock(e.resolver, func() time.Time { return time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) })

	_, err = e.resolvePinned("alice", pinned.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 0, count(), "a pinned connection is not counted")
	for i := 1; i <= 2; i++ {
		_, err = e.resolvePinned("alice", legacy.ID)
		require.NoError(t, err)
		assert.EqualValues(t, i, count())
	}
}

// A connection with allowed hosts is used only where a step names it, so it
// is never an integration's default: not the first one, and not by choice.
func TestPinnedConnectionIsNeverTheDefault(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()

	first, err := e.createPinned("alice", "pinned first", "api.example.com")
	require.NoError(t, err)
	assert.False(t, first.IsDefault, "the first connection of an integration is not made the default when it is pinned")

	legacy, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "svc", Name: "unpinned", Kind: connections.APIKeyKindAPIKey, Fields: map[string]string{"api_key": "k"},
	})
	require.NoError(t, err)
	assert.True(t, legacy.IsDefault, "an unpinned connection still becomes the default when there is none")

	second, err := e.createPinned("alice", "pinned second", "api.example.com")
	require.NoError(t, err)
	assert.False(t, second.IsDefault)

	for _, id := range []string{first.ID, second.ID} {
		_, err = e.svc.SetDefault(ctx, "alice", id)
		require.Error(t, err)
		assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
		assert.Contains(t, err.Error(), "a connection with allowed hosts is used only where a step names it")
	}
	got, err := e.svc.Get(ctx, "alice", legacy.ID)
	require.NoError(t, err)
	assert.True(t, got.IsDefault, "the refused change left the existing default alone")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE user_id = 'alice' AND is_default`))
}

func TestPinnedConnectionDoesNotTakeTheDefaultFromAnUnpinnedOne(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()
	// Saved before the integration required hosts: the default of "pinsvc".
	old, err := e.createPinned("alice", "old", "api.example.com")
	require.NoError(t, err)
	e.unpin(old.ID)
	_, err = e.raw.Exec(`UPDATE connections SET is_default = true WHERE id = $1`, old.ID)
	require.NoError(t, err)

	_, err = e.createPinned("alice", "new", "api.example.com")
	require.NoError(t, err)
	got, err := e.svc.Get(ctx, "alice", old.ID)
	require.NoError(t, err)
	assert.True(t, got.IsDefault, "creating a pinned connection leaves the default where it was")
}

func TestPinnedOrgConnectionIsNeverTheDefault(t *testing.T) {
	e := pinnedEnv(t)
	e.svc.WithOrgConnections(true)
	ctx := asIn(acme)
	org, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "ada", OrgID: "org-1", IntegrationID: "pinsvc", Name: "org pinned", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": secretCanary}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)
	assert.False(t, org.IsDefault)
	_, err = e.svc.SetDefaultOrg(ctx, "ada", "org-1", org.ID)
	require.Error(t, err)
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
}

// Grants mode is for pasted credentials only: an OAuth connection's refreshes
// are not audited, so one made through the flow is owner-mode, and a row that
// asks for grants with another auth kind is refused by the store.
func TestGrantsModeIsOnlyForPastedCredentials(t *testing.T) {
	e := pinnedEnv(t)
	oauth := e.connect("alice", "gh")
	assert.Equal(t, core.ConnectionAccessOwner, oauth.AccessMode)
	assert.Nil(t, oauth.AllowedHosts)

	key, err := e.createPinned("alice", "key", "api.example.com")
	require.NoError(t, err)
	assert.Equal(t, core.ConnectionAuthAPIKey, key.AuthKind)
	assert.Equal(t, core.ConnectionAccessGrants, key.AccessMode)

	bad := &core.Connection{
		ID: "c-oauth-grants", OwnerKind: core.ConnectionOwnerUser, UserID: "alice", IntegrationID: "github", AuthKind: core.ConnectionAuthOAuth2,
		Name: "bad", Status: core.ConnectionStatusActive, Scopes: []string{}, AccessMode: core.ConnectionAccessGrants, AllowedHosts: []string{"api.example.com"},
	}
	err = e.store.CreateConnection(context.Background(), bad, nil, core.ConnectionEvent{Kind: core.ConnectionEventCreated, UserID: "alice", Actor: "user:alice"})
	require.ErrorIs(t, err, core.ErrGrantsModeNeedsPastedKey)
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connections WHERE id = 'c-oauth-grants'`))
}

// Until the grant check exists, a grants-mode connection is used by no one:
// every door refuses it, whoever asks, and an unknown mode with it.
func TestGrantsModeConnectionIsUsedByNoOne(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	require.Equal(t, core.ConnectionAccessGrants, conn.AccessMode)

	check := func(step string, err error) {
		t.Helper()
		require.Error(t, err, step)
		assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err), step)
		var ce *connections.Error
		require.ErrorAs(t, err, &ce, step)
		assert.Equal(t, "not_granted", ce.Reason, step)
		assert.Equal(t, `connection "pinned" is used only by workflows an admin has granted it to`, ce.Message, step)
		assert.NotContains(t, err.Error(), secretCanary, step)
	}
	run := e.newRun("alice")
	ref := connections.Ref{ConnectionID: conn.ID}
	_, err = e.resolver.ForCall(ctx, serverCall(run), ref)
	check("ForCall", err)
	_, err = e.resolver.ForUser(ctx, "alice", ref)
	check("ForUser", err)
	check("UsableBy", e.resolver.UsableBy(ctx, "alice", "", ref))
	usable, err := e.resolver.Usable(ctx, serverCall(run), []connections.Ref{ref})
	require.NoError(t, err)
	check("Usable", usable[ref])

	// A trigger that listens through it: pinsvc is a request integration, but
	// the trigger names the connection, and that is all ForTrigger resolves.
	now := fixedNow
	trigID := "trg-" + conn.ID[len(conn.ID)-8:]
	connID := conn.ID
	require.NoError(t, triggertest.Create(ctx, e.repo, &core.Trigger{
		ID: trigID, UserID: "alice", ProjectID: "test-project", Name: trigID, Kind: core.TriggerKindIntegration,
		Enabled: true, Workflow: "w", NoMachine: true, ConnectionID: &connID,
		Config: []byte(`{"integration":"pinsvc"}`), CreatedAt: now, UpdatedAt: now,
	}))
	_, err = e.resolver.ForTrigger(ctx, connections.TriggerSite{TriggerID: trigID, Placement: connections.PlacementServer})
	check("ForTrigger", err)
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = 'used'`, conn.ID), "a refused use is not recorded as a use")

	// A mode this code does not know is refused too.
	_, err = e.raw.Exec(`ALTER TABLE connections DROP CONSTRAINT connections_access_mode_check`)
	require.NoError(t, err)
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'future' WHERE id = $1`, conn.ID)
	require.NoError(t, err)
	_, err = e.resolver.ForCall(ctx, serverCall(run), ref)
	check("unknown mode", err)

	// The documented fix-forward: owner mode again, and it resolves.
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, conn.ID)
	require.NoError(t, err)
	_, err = e.resolver.ForCall(ctx, serverCall(run), ref)
	require.NoError(t, err)
}

// An admin's pinned org connection is not usable by a member's run, whatever
// the membership: the member is refused for the mode, not for the org.
func TestPinnedOrgConnectionIsRefusedToAMembersRun(t *testing.T) {
	e := pinnedEnv(t)
	e.svc.WithOrgConnections(true)
	ctx := asIn(acme)
	org, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "ada", OrgID: "org-1", IntegrationID: "pinsvc", Name: "org pinned", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": secretCanary}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)

	run := e.newRunInOrg("dana", "org-1")
	_, err = e.resolver.ForCall(ctx, serverCall(run), connections.Ref{ConnectionID: org.ID})
	require.Error(t, err)
	var ce *connections.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "not_granted", ce.Reason)
	assert.Equal(t, connections.CodeFailedPrecondition, ce.Code)

	// The admin who made it is refused the same way in a run of the org.
	_, err = e.resolver.ForCall(ctx, serverCall(e.newRunInOrg("ada", "org-1")), connections.Ref{ConnectionID: org.ID})
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "not_granted", ce.Reason)
}

// The rollback hold: both releases refuse a needs_reauth connection, so a
// pinned key marked that way is not used, and it stays refused until the hold
// is lifted by hand.
func TestHeldPinnedConnectionIsRefused(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "held", "api.example.com")
	require.NoError(t, err)
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, conn.ID)
	require.NoError(t, err)
	_, err = e.resolveGrantsMode("alice", conn.ID)
	require.NoError(t, err, "before the hold")

	n, err := e.raw.Exec(`UPDATE connections SET status = 'needs_reauth', status_reason = 'rollback_hold_pinned'
		WHERE allowed_hosts IS NOT NULL AND status = 'active' AND deleted_at IS NULL`)
	require.NoError(t, err)
	rows, _ := n.RowsAffected()
	require.EqualValues(t, 1, rows)

	for _, ref := range []connections.Ref{{ConnectionID: conn.ID}} {
		_, err = e.resolver.ForCall(context.Background(), serverCall(e.newRun("alice")), ref)
		require.Error(t, err)
		assert.Equal(t, connections.CodeNeedsReauth, connections.CodeOf(err))
	}
	require.Error(t, e.resolver.UsableBy(context.Background(), "alice", "", connections.Ref{ConnectionID: conn.ID}))

	// The token source (the refresh-after-rejection path) refuses it as well.
	_, _, err = e.tokens.RefreshAfterRejection(context.Background(), "alice", conn.ID, 0)
	require.Error(t, err)

	_, err = e.raw.Exec(`UPDATE connections SET status = 'active', status_reason = NULL WHERE status_reason = 'rollback_hold_pinned'`)
	require.NoError(t, err)
	_, err = e.resolveGrantsMode("alice", conn.ID)
	require.NoError(t, err, "after the hold is lifted")
}

// A default row that carries hosts is no default: old-release code or a
// hand-run UPDATE cannot make a pinned key implicit.
func TestPinnedDefaultRowIsNotAnImplicitConnection(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	_, err = e.raw.Exec(`UPDATE connections SET is_default = true, access_mode = 'owner' WHERE id = $1`, conn.ID)
	require.NoError(t, err)

	_, err = e.resolver.ForCall(context.Background(), serverCall(e.newRun("alice")), connections.Ref{IntegrationID: "pinsvc"})
	require.Error(t, err, "an integration alone must not pick the pinned default")
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = 'used'`, conn.ID))

	_, err = e.resolver.ForCall(context.Background(), serverCall(e.newRun("alice")), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err, "naming it still works")
}

// Testing a connection reads its secret first, so a grants-mode or host-pinned
// connection is refused BEFORE anything is read, audited or sent, whatever its
// integration's manifest says about a probe.
func TestServiceTestRefusesAGrantsModeOrPinnedConnectionBeforeTheSecret(t *testing.T) {
	e, st := newAuditEnv(t)
	svc := connections.NewService(st, e.vault, e.providers, connections.NewTokenSource(st, e.vault, e.providers, redirectingDoer{target: e.gh.srv}), nil, redirectingDoer{target: e.gh.srv})
	e.gh.mu.Lock()
	e.gh.probeAuth = "untouched"
	e.gh.mu.Unlock()

	grants := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-test-1")
	// A pinned row that is in owner mode (a hand fix-forward) is still held.
	pinnedOwner := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-test-2")
	_, err := e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, pinnedOwner.ID)
	require.NoError(t, err)

	for name, conn := range map[string]*core.Connection{"grants mode": grants, "pinned, owner mode": pinnedOwner} {
		before := len(e.eventsOf(conn.ID))
		st.secretReads.Store(0)
		res, err := svc.Test(context.Background(), "alice", conn.ID)
		require.Error(t, err, name)
		assert.Nil(t, res, name)
		assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err), name)
		var ce *connections.Error
		require.ErrorAs(t, err, &ce, name)
		assert.Equal(t, "not_granted", ce.Reason, name)
		assert.Zero(t, st.secretReads.Load(), "%s: the secret was not read", name)
		assert.Equal(t, before, len(e.eventsOf(conn.ID)), "%s: no used or sent row was written", name)
		assert.NotContains(t, err.Error(), "key-canary-test", name)
	}
	e.gh.mu.Lock()
	assert.Equal(t, "untouched", e.gh.probeAuth, "nothing was sent")
	e.gh.mu.Unlock()

	// An ordinary owner-mode connection is tested as before.
	owner := e.apiKeyConnectionFor("github", "alice", "", core.ConnectionAccessOwner, "ghp_owner_canary")
	res, err := svc.Test(context.Background(), "alice", owner.ID)
	require.NoError(t, err)
	assert.True(t, res.OK)
}

// The Host header refusal says what is wrong with the request: the header, not a
// listed host. The same text holds for "api.example.com:443", whose name is
// listed.
func TestHostHeaderRefusalNamesTheHeaderNotAListedHost(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-hdr")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	for _, header := range []string{"api.example.com:443", "api.example.com:8443", "evil.example.net", "API.EXAMPLE.COM:443"} {
		req := mustReq(t, "https://api.example.com/x")
		req.Host = header
		err := got.Apply(req)
		var refused *connections.HostRefusedError
		require.ErrorAs(t, err, &refused, header)
		assert.Contains(t, err.Error(), "the Host header does not match the URL", header)
		assert.NotContains(t, err.Error(), "refused api.example.com", "%s: the listed host is not the one refused", header)
		assert.Empty(t, req.Header.Get("Authorization"), header)
	}
	// With the port the header names, it is the header's host in the audit row.
	denied := e.rowsOfKind(conn.ID, core.ConnectionEventDenied)
	require.Len(t, denied, 4)
	assert.Equal(t, "api.example.com", denied[0].Host)
	assert.Equal(t, "evil.example.net", denied[2].Host)
}
