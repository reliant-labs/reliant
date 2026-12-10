// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/pkg/guardedhttp"
)

// The audit of a connection's use, against a real database: a grants-mode
// connection is audited fail-closed, one row per request, with host and
// status and nothing of the path.

// auditedStore is the connection vault with a switch that fails the audit
// inserts and a count of the secret reads.
type auditedStore struct {
	connectionvault.Service
	failInserts atomic.Bool
	secretReads atomic.Int32
}

var errAuditDown = errors.New("audit store is down")

func (s *auditedStore) AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error {
	if s.failInserts.Load() {
		return errAuditDown
	}
	return s.Service.AppendConnectionEvent(ctx, ev)
}

func (s *auditedStore) InsertConnectionEvent(ctx context.Context, ev core.ConnectionEvent) (int64, error) {
	if s.failInserts.Load() {
		return 0, errAuditDown
	}
	return s.Service.InsertConnectionEvent(ctx, ev)
}

func (s *auditedStore) GetOwnedSecrets(ctx context.Context, owner core.ConnectionOwner, id string) (map[string]core.ConnectionSecret, error) {
	s.secretReads.Add(1)
	return s.Service.GetOwnedSecrets(ctx, owner, id)
}

// auditEnv is an env whose resolver and token source read through an
// auditedStore.
func newAuditEnv(t *testing.T) (*env, *auditedStore) {
	t.Helper()
	e := newEnv(t)
	st := &auditedStore{Service: e.store}
	tokens := connections.NewTokenSource(st, e.vault, e.providers, nil)
	e.resolver = connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Grants: ormstore.NewConnectionGrantExtStore(e.repo.ORM()), Drafts: ormstore.NewWorkflowDraftExtStore(e.repo.ORM()), Attendance: attendedByPerson{}, Store: st, Tokens: tokens,
	})
	return e, st
}

// apiKeyConnection stores a connection of integration "svc" holding key, for
// user (or, when orgID is set, the org), in the given access mode.
func (e *env) apiKeyConnection(user, orgID, mode, key string) *core.Connection {
	e.t.Helper()
	conn := e.apiKeyConnectionFor("", user, orgID, mode, key)
	if mode == core.ConnectionAccessGrants {
		e.grantAttendedAgentsQuietly(conn)
	}
	return conn
}

// grantAttendedAgentsQuietly is grantAttendedAgents without its lifecycle row,
// so a test of the use audit counts the rows of uses alone.
func (e *env) grantAttendedAgentsQuietly(conn *core.Connection) {
	e.t.Helper()
	e.grantAttendedAgents(conn)
	_, err := e.raw.Exec(`DELETE FROM connection_events WHERE connection_id = $1 AND kind = 'grant_created'`, conn.ID)
	require.NoError(e.t, err)
}

func (e *env) apiKeyConnectionFor(integration, user, orgID, mode, key string) *core.Connection {
	e.t.Helper()
	ctx := context.Background()
	id := "conn_" + uuid.NewString()[:8]
	tenant, kind := vault.UserTenant(user), core.ConnectionOwnerUser
	var org *string
	if orgID != "" {
		tenant, kind, org = vault.OrgTenant(orgID), core.ConnectionOwnerOrg, &orgID
	}
	var hosts []string
	if mode == core.ConnectionAccessGrants {
		hosts = []string{"api.example.com"}
	}
	ct, err := e.vault.Seal(ctx, tenant, []byte(key), connections.PinnedSecretAAD(id, core.SecretFieldAPIKey, hosts))
	require.NoError(e.t, err)
	keyID, err := vault.KeyIDOf(ct)
	require.NoError(e.t, err)
	conn := &core.Connection{
		ID: id, OwnerKind: kind, OrgID: org, UserID: user, IntegrationID: "svc",
		AuthKind: core.ConnectionAuthAPIKey, Name: "n-" + id, Status: core.ConnectionStatusActive, Scopes: []string{},
		AccessMode: mode,
	}
	conn.AllowedHosts = hosts
	if integration != "" {
		conn.IntegrationID = integration
	}
	require.NoError(e.t, e.store.CreateConnection(ctx, conn,
		[]core.ConnectionSecret{{ConnectionID: id, Field: core.SecretFieldAPIKey, VaultKeyID: keyID, Ciphertext: ct}},
		core.ConnectionEvent{UserID: user, Kind: core.ConnectionEventCreated, Actor: connections.ActorUser(user)}))
	return conn
}

func (e *env) eventsOf(connID string) []core.ConnectionEvent {
	e.t.Helper()
	evs, err := e.store.QueryConnectionEvents(context.Background(), core.ConnectionEventFilter{ConnectionID: connID, Limit: 500})
	require.NoError(e.t, err)
	for i, j := 0, len(evs)-1; i < j; i, j = i+1, j-1 {
		evs[i], evs[j] = evs[j], evs[i]
	}
	return evs
}

func (e *env) forCall(run string, ref connections.Ref) (*connections.Resolved, error) {
	return e.resolver.ForCall(context.Background(), connections.CallSite{RunID: run, NodeID: "n1", ToolCallID: "tc1", Placement: connections.PlacementServer, ActingPerson: true}, ref)
}

func kindsOf(evs []core.ConnectionEvent) []string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Kind)
	}
	return out
}

func TestAudit_GrantsModeInsertFailureMeansNoUseAndNoTokenRead(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-1")
	run := e.newRun("alice")

	st.failInserts.Store(true)
	got, err := e.forCall(run, connections.Ref{ConnectionID: conn.ID})
	require.Error(t, err)
	require.Nil(t, got)
	require.Equal(t, connections.CodeUnavailable, connections.CodeOf(err))
	require.NotContains(t, err.Error(), "key-canary-1")
	require.Zero(t, st.secretReads.Load(), "the token is never read when the audit cannot be written")
	require.Equal(t, []string{core.ConnectionEventCreated}, kindsOf(e.eventsOf(conn.ID)))

	st.failInserts.Store(false)
	got, err = e.forCall(run, connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	require.Equal(t, conn.ID, got.ConnectionID)
	require.NotZero(t, st.secretReads.Load())
	evs := e.eventsOf(conn.ID)
	require.Equal(t, []string{core.ConnectionEventCreated, core.ConnectionEventUsed}, kindsOf(evs))
	used := evs[1]
	require.Equal(t, core.ConnectionOutcomeAllowed, used.Outcome)
	require.Equal(t, "run-"+run, "run-"+used.RunID)
	require.Equal(t, "n1", used.NodeID)
	require.Equal(t, "alice", used.UserID)
}

func TestAudit_OwnerModeStaysBestEffort(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessOwner, "key-canary-2")
	run := e.newRun("alice")

	st.failInserts.Store(true)
	got, err := e.forCall(run, connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err, "an owner-mode connection is used whether or not its audit row could be written")
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	require.NoError(t, got.Apply(req), "and sends no per-request rows")

	st.failInserts.Store(false)
	got, err = e.forCall(run, connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	require.NoError(t, got.Apply(req))
	require.Equal(t, []string{core.ConnectionEventCreated, core.ConnectionEventUsed}, kindsOf(e.eventsOf(conn.ID)), "no sent rows")
}

func TestAudit_SentRowFailureSendsNothing(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-3")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	target := "https://api.example.com/v2/people/rec_12345?email=pii@example.com"

	st.failInserts.Store(true)
	_, err = guardedhttp.Do(context.Background(), pinnedClient(srv), http.MethodGet, mustURL(t, target), http.Header{}, nil, 1<<20, got)
	require.Error(t, err)
	require.ErrorContains(t, err, "applying credential")
	require.Zero(t, hits.Load(), "nothing was sent")
	require.NotContains(t, err.Error(), "key-canary-3")
}

func TestAudit_SentRowsHoldHostAndMethodAndStatusFillsInAfterTheResponse(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-4")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	statuses := []int{http.StatusCreated, http.StatusTooManyRequests}
	var n atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer key-canary-4", r.Header.Get("Authorization"))
		w.WriteHeader(statuses[n.Add(1)-1])
	}))
	defer srv.Close()
	u := mustURL(t, "https://api.example.com/v2/people/rec_12345?email=pii@example.com")
	client := pinnedClient(srv)

	for _, want := range statuses {
		resp, err := guardedhttp.Do(context.Background(), client, http.MethodPost, u, http.Header{}, []byte(`{"name":"pii body"}`), 1<<20, got)
		require.NoError(t, err)
		require.Equal(t, want, resp.StatusCode)
	}

	var sent []core.ConnectionEvent
	for _, ev := range e.eventsOf(conn.ID) {
		if ev.Kind == core.ConnectionEventSent {
			sent = append(sent, ev)
		}
	}
	require.Len(t, sent, 2, "one row per request")
	for i, ev := range sent {
		require.Equal(t, "api.example.com", ev.Host)
		require.Equal(t, "POST", ev.Method)
		require.Equal(t, statuses[i], ev.HTTPStatus, "the status is filled in after the response")
		require.Equal(t, core.ConnectionOutcomeSent, ev.Outcome)
		require.Equal(t, "tc1", ev.ToolCallID)
	}

	// No column of the connection's rows holds the path, query, a header
	// value, the body or the key.
	for _, banned := range []string{"rec_12345", "email", "pii", "key-canary-4", "/v2"} {
		require.Zero(t, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND (connection_events::text LIKE '%' || $2 || '%')`, conn.ID, banned), banned)
	}
}

func TestAudit_FailedRequestLeavesTheStatusEmpty(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-5")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	client := pinnedClient(srv)
	srv.Close()

	_, err = guardedhttp.Do(context.Background(), client, http.MethodGet, mustURL(t, "https://api.example.com/"), http.Header{}, nil, 1<<20, got)
	require.Error(t, err)
	evs := e.eventsOf(conn.ID)
	require.Equal(t, core.ConnectionEventSent, evs[len(evs)-1].Kind)
	require.Zero(t, evs[len(evs)-1].HTTPStatus)
}

func TestAudit_PlainHTTPIsRefusedWithNoRowAndNoCredential(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-6")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	// The https-only refusal is not a host denial: no row. (A refused host
	// writes a "denied" row; audit_internal_test.go covers it with a pinned
	// host list.)
	req, _ := http.NewRequest(http.MethodGet, "http://api.example.com/x", nil)
	require.Error(t, got.Apply(req))
	require.Empty(t, req.Header.Get("Authorization"))
	for _, ev := range e.eventsOf(conn.ID) {
		require.NotEqual(t, core.ConnectionEventSent, ev.Kind)
	}
}

// pinnedClient is a client that reaches srv whatever host the URL names, so a
// request keeps the connection's own host (api.example.com) and its host list
// is what is exercised; the server's certificate is not that host's.
func pinnedClient(srv *httptest.Server) *http.Client {
	addr := srv.Listener.Addr().String()
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // the test server stands in for api.example.com
	}}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

// The visibility matrix of the audit trail: org admins see every row of an
// org connection, a member only their own, a non-member nothing, an agent
// credential (an admin's CLI login) only its own rows, and a personal
// connection is its owner's alone.
func TestQueryEvents_VisibilityMatrix(t *testing.T) {
	e, _ := newAuditEnv(t)
	e.svc.WithOrgConnections(true)
	conn := e.apiKeyConnection("ada", "org-1", core.ConnectionAccessGrants, "key-canary-7")

	members := orgRoles{"org-1": {"olivia": "owner", "ada": "admin", "dana": "member", "erin": "member"}}
	for _, user := range []string{"dana", "ada", "ada", "olivia"} {
		_, err := e.resolver.ForCall(authz.WithMembership(context.Background(), members), serverCall(e.newRunInOrg(user, "org-1")), connections.Ref{ConnectionID: conn.ID})
		require.NoError(t, err, user)
	}
	require.Len(t, e.eventsOf(conn.ID), 5, "created + four uses")

	person := func(m authz.Membership) context.Context { return asIn(m) }
	software := authz.WithCredentialKind(authz.WithMembership(context.Background(), members), authz.CredentialKindSoftware)
	f := core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 100}

	users := func(evs []core.ConnectionEvent) map[string]int {
		out := map[string]int{}
		for _, ev := range evs {
			out[ev.UserID]++
		}
		return out
	}

	adminView, err := e.svc.QueryEvents(person(members), "olivia", "org-1", f)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"ada": 3, "dana": 1, "olivia": 1}, users(adminView), "an owner sees every member's rows")
	adminView, err = e.svc.QueryEvents(person(members), "ada", "org-1", f)
	require.NoError(t, err)
	require.Len(t, adminView, 5, "an admin sees every member's rows")

	memberView, err := e.svc.QueryEvents(person(members), "dana", "org-1", f)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"dana": 1}, users(memberView), "a member sees only their own")

	agentView, err := e.svc.QueryEvents(software, "ada", "org-1", f)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"ada": 3}, users(agentView), "an admin's agent credential sees only the admin's own rows")

	noRows, err := e.svc.QueryEvents(person(members), "erin", "org-1", f)
	require.NoError(t, err)
	require.Empty(t, noRows, "a member who never used it sees nothing")

	_, err = e.svc.QueryEvents(person(members), "mallory", "org-1", f)
	require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err), "a non-member is refused")
	_, err = e.svc.QueryEvents(person(members), "dana", "org-2", f)
	require.Error(t, err, "another org's id reads nothing")

	// A lookup that cannot answer is never a wider view.
	_, err = e.svc.QueryEvents(asIn(membershipOutage{}), "ada", "org-1", f)
	require.Equal(t, connections.CodeUnavailable, connections.CodeOf(err))
	_, err = e.svc.QueryEvents(asIn(roleOutage{members}), "ada", "org-1", f)
	require.Equal(t, connections.CodeUnavailable, connections.CodeOf(err), "an admin's role that cannot be read is an outage, not a member view")
	unk, err := e.svc.QueryEvents(asIn(unknownRoles{members}), "ada", "org-1", f)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"ada": 3}, users(unk), "an unknown role is treated as a member")
}

func TestQueryEvents_PersonalConnectionIsItsOwnersAlone(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-8")
	_, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	f := core.ConnectionEventFilter{ConnectionID: conn.ID}

	evs, err := e.svc.QueryEvents(context.Background(), "alice", "", f)
	require.NoError(t, err)
	require.Len(t, evs, 2)

	_, err = e.svc.QueryEvents(context.Background(), "bob", "", f)
	require.ErrorIs(t, err, connections.ErrNotFound)
	// Naming an org does not make someone else's personal connection readable.
	_, err = e.svc.QueryEvents(asIn(acme), "dana", "org-1", f)
	require.ErrorIs(t, err, connections.ErrNotFound)
}

func TestQueryEvents_FiltersAndKeysetPaging(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-9")
	runA, runB := e.newRun("alice"), e.newRun("alice")
	for _, run := range []string{runA, runA, runB} {
		_, err := e.forCall(run, connections.Ref{ConnectionID: conn.ID})
		require.NoError(t, err)
	}
	ctx := context.Background()

	byRun, err := e.svc.QueryEvents(ctx, "alice", "", core.ConnectionEventFilter{ConnectionID: conn.ID, RunID: runA})
	require.NoError(t, err)
	require.Len(t, byRun, 2)

	byKind, err := e.svc.QueryEvents(ctx, "alice", "", core.ConnectionEventFilter{ConnectionID: conn.ID, Kinds: []string{core.ConnectionEventCreated}})
	require.NoError(t, err)
	require.Equal(t, []string{core.ConnectionEventCreated}, kindsOf(byKind))

	future := time.Now().Add(time.Hour)
	since, err := e.svc.QueryEvents(ctx, "alice", "", core.ConnectionEventFilter{ConnectionID: conn.ID, Since: &future})
	require.NoError(t, err)
	require.Empty(t, since)

	var seen []int64
	var before int64
	for {
		page, err := e.svc.QueryEvents(ctx, "alice", "", core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 2, BeforeID: before})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		require.LessOrEqual(t, len(page), 2)
		for _, ev := range page {
			seen = append(seen, ev.ID)
		}
		before = page[len(page)-1].ID
	}
	require.Len(t, seen, 4)
	for i := 1; i < len(seen); i++ {
		assert.Greater(t, seen[i-1], seen[i], "newest first, no row twice")
	}
}

// Testing a connection reads its secret and sends it, so it is audited like
// any other use of a grants-mode connection: the "used" row first, a "sent"
// row for the probe, and a failure to write either means nothing is read or
// sent.
func TestAudit_ConnectionTestIsAuditedAndFailsClosed(t *testing.T) {
	e, st := newAuditEnv(t)
	svc := connections.NewService(st, e.vault, e.providers, connections.NewTokenSource(st, e.vault, e.providers, redirectingDoer{target: e.gh.srv}), nil, redirectingDoer{target: e.gh.srv})
	conn := e.apiKeyConnectionFor("github", "alice", "", core.ConnectionAccessGrants, "ghp_probe_canary")
	e.grantAttendedAgentsQuietly(conn)

	st.failInserts.Store(true)
	_, err := svc.Test(context.Background(), "alice", conn.ID)
	require.Error(t, err)
	require.Equal(t, connections.CodeUnavailable, connections.CodeOf(err))
	require.Zero(t, st.secretReads.Load(), "the secret is not read when the audit cannot be written")
	require.Equal(t, []string{core.ConnectionEventCreated}, kindsOf(e.eventsOf(conn.ID)))

	st.failInserts.Store(false)
	res, err := svc.Test(context.Background(), "alice", conn.ID)
	require.NoError(t, err)
	require.True(t, res.OK, "%+v", res)
	evs := e.eventsOf(conn.ID)
	require.Equal(t, []string{core.ConnectionEventCreated, core.ConnectionEventUsed, core.ConnectionEventSent}, kindsOf(evs))
	require.Equal(t, "alice", evs[1].UserID)
	require.Equal(t, connections.ActorUser("alice"), evs[1].Actor)
	require.Equal(t, "api.github.com", evs[2].Host)
	require.Equal(t, "GET", evs[2].Method)
	require.Equal(t, 200, evs[2].HTTPStatus, "the probe's status is recorded")
	require.Equal(t, "Bearer ghp_probe_canary", e.gh.probeAuth)
	require.Zero(t, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND connection_events::text LIKE '%/user%'`, conn.ID), "no path")
}

func TestAudit_ConnectionTestFailedSentInsertSendsNothing(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnectionFor("github", "alice", "", core.ConnectionAccessGrants, "ghp_probe_canary")
	e.grantAttendedAgentsQuietly(conn)
	e.gh.mu.Lock()
	e.gh.probeAuth = "untouched"
	e.gh.mu.Unlock()

	failing := &failOnKind{auditedStore: st, kind: core.ConnectionEventSent}
	svc := connections.NewService(failing, e.vault, e.providers, connections.NewTokenSource(failing, e.vault, e.providers, redirectingDoer{target: e.gh.srv}), nil, redirectingDoer{target: e.gh.srv})
	_, err := svc.Test(context.Background(), "alice", conn.ID)
	require.Error(t, err)
	require.Equal(t, connections.CodeUnavailable, connections.CodeOf(err))
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	require.Equal(t, "untouched", e.gh.probeAuth, "the probe was never sent")
}

func TestAudit_ConnectionTestOfAnOwnerModeConnectionStaysAsItWas(t *testing.T) {
	e, st := newAuditEnv(t)
	svc := connections.NewService(st, e.vault, e.providers, connections.NewTokenSource(st, e.vault, e.providers, redirectingDoer{target: e.gh.srv}), nil, redirectingDoer{target: e.gh.srv})
	conn := e.apiKeyConnectionFor("github", "alice", "", core.ConnectionAccessOwner, "ghp_owner_canary")
	st.failInserts.Store(true)
	res, err := svc.Test(context.Background(), "alice", conn.ID)
	require.NoError(t, err)
	require.True(t, res.OK)
}

// failOnKind fails the insert of one kind of event.
type failOnKind struct {
	*auditedStore
	kind string
}

func (f *failOnKind) InsertConnectionEvent(ctx context.Context, ev core.ConnectionEvent) (int64, error) {
	if ev.Kind == f.kind {
		return 0, errAuditDown
	}
	return f.auditedStore.InsertConnectionEvent(ctx, ev)
}

// A grants-mode connection's secret is read only through an audited use: the
// unaudited reader (a webhook verifying a delivery) refuses it.
func TestAudit_UnauditedTokenReaderRefusesAGrantsModeConnection(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-10")
	_, err := e.tokens.Token(context.Background(), "alice", conn.ID)
	require.Error(t, err)
	require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	require.NotContains(t, err.Error(), "key-canary-10")

	owner := e.apiKeyConnection("alice", "", core.ConnectionAccessOwner, "key-canary-11")
	_, err = e.tokens.Token(context.Background(), "alice", owner.ID)
	require.NoError(t, err)
}

// A grants-mode connection that is not an API key or basic credential is
// refused at resolve, before anything is audited or read.
func TestAudit_ResolveRefusesAGrantGatedConnectionThatIsNotAnAPIKey(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-12")
	_, err := e.raw.Exec(`UPDATE connections SET auth_kind = 'oauth2' WHERE id = $1`, conn.ID)
	require.NoError(t, err)
	_, err = e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.Error(t, err)
	require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	require.Zero(t, st.secretReads.Load())
	require.Equal(t, []string{core.ConnectionEventCreated}, kindsOf(e.eventsOf(conn.ID)))
}

// A real redirect through a real client: the credential is signed once, rides
// the hop, and each hop is its own row with its own status.
func TestAudit_RedirectHopsEachGetARow(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-13")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/b", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/b", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client := pinnedClient(srv)
	client.CheckRedirect = func(next *http.Request, _ []*http.Request) error { return got.AuditRedirect(next) }

	resp, err := guardedhttp.Do(context.Background(), client, http.MethodPost, mustURL(t, "https://api.example.com/a?secret=q"), http.Header{}, []byte("body"), 1<<20, got)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var sent []core.ConnectionEvent
	for _, ev := range e.eventsOf(conn.ID) {
		if ev.Kind == core.ConnectionEventSent {
			sent = append(sent, ev)
		}
	}
	require.Len(t, sent, 2)
	require.Equal(t, []int{307, 201}, []int{sent[0].HTTPStatus, sent[1].HTTPStatus})

	// The same flow when the second hop's row cannot be written: one request
	// reaches the server.
	hits.Store(0)
	st.failInserts.Store(false)
	failing := &failOnNthSent{auditedStore: st, failAt: 2}
	res2, err := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Grants: ormstore.NewConnectionGrantExtStore(e.repo.ORM()), Drafts: ormstore.NewWorkflowDraftExtStore(e.repo.ORM()), Attendance: attendedByPerson{}, Store: failing,
		Tokens: connections.NewTokenSource(failing, e.vault, e.providers, nil),
	}).ForCall(context.Background(), connections.CallSite{RunID: e.newRun("alice"), Placement: connections.PlacementServer, ActingPerson: true}, connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	client.CheckRedirect = func(next *http.Request, _ []*http.Request) error { return res2.AuditRedirect(next) }
	_, err = guardedhttp.Do(context.Background(), client, http.MethodPost, mustURL(t, "https://api.example.com/a"), http.Header{}, []byte("body"), 1<<20, res2)
	require.Error(t, err)
	require.EqualValues(t, 1, hits.Load(), "only the first credentialed request reached the server")
}

// failOnNthSent lets the first n-1 "sent" inserts through and fails the nth.
type failOnNthSent struct {
	*auditedStore
	failAt int
	seen   atomic.Int32
}

func (f *failOnNthSent) InsertConnectionEvent(ctx context.Context, ev core.ConnectionEvent) (int64, error) {
	if ev.Kind == core.ConnectionEventSent && int(f.seen.Add(1)) >= f.failAt {
		return 0, errAuditDown
	}
	return f.auditedStore.InsertConnectionEvent(ctx, ev)
}

// Usable and UsableBy never report a connection usable that ForCall would
// refuse: a grant-gated connection that is not an API key is refused alike.
func TestAudit_UsableAgreesWithResolveOnAGrantGatedNonAPIKey(t *testing.T) {
	e, _ := newAuditEnv(t)
	good := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-14")
	bad := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-15")
	_, err := e.raw.Exec(`UPDATE connections SET auth_kind = 'oauth2' WHERE id = $1`, bad.ID)
	require.NoError(t, err)
	run := e.newRun("alice")
	site := connections.CallSite{RunID: run, Placement: connections.PlacementServer, ActingPerson: true}

	out, err := e.resolver.Usable(context.Background(), site, []connections.Ref{{ConnectionID: good.ID}, {ConnectionID: bad.ID}})
	require.NoError(t, err)
	require.NoError(t, out[connections.Ref{ConnectionID: good.ID}])
	require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(out[connections.Ref{ConnectionID: bad.ID}]))

	// UsableBy has no run, so a grants-mode connection is never usable there.
	require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(e.resolver.UsableBy(context.Background(), "alice", "", connections.Ref{ConnectionID: good.ID})))
	require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(e.resolver.UsableBy(context.Background(), "alice", "", connections.Ref{ConnectionID: bad.ID})))
	_, err = e.forCall(run, connections.Ref{ConnectionID: bad.ID})
	require.Error(t, err)
}
