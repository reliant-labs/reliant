// Copyright (c) 2025 Reliant Labs
package linearaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/vault"
)

// fakeLinear serves POST /graphql's teams query per token: the workspace
// the token is for and the teams its user can see (Linear's `teams`: public
// teams plus the private teams the user is a member of). Pages are perPage
// long, with an opaque cursor, as Linear's are.
type fakeLinear struct {
	t       *testing.T
	srv     *httptest.Server
	perPage int

	mu    sync.Mutex
	users map[string]fakeUser // token -> what it sees
	calls int
	// failPage answers a token's Nth page (0-based) with a status.
	failPage map[string][2]int
	// gqlError answers a token with HTTP 200 and this GraphQL error code.
	gqlError map[string]string
	// endless answers every page with hasNextPage and a fresh cursor.
	endless bool
}

type fakeUser struct {
	org   string
	teams []fakeTeam
}

type fakeTeam struct{ id, key string }

func newFakeLinear(t *testing.T) *fakeLinear {
	f := &fakeLinear{t: t, perPage: 2, users: map[string]fakeUser{}, failPage: map[string][2]int{}, gqlError: map[string]string{}}
	f.srv = netguardtest.NewServer(t, http.HandlerFunc(f.serve))
	return f
}

func (f *fakeLinear) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
		http.NotFound(w, r)
		return
	}
	assert.Equal(f.t, "application/json", r.Header.Get("Content-Type"))
	auth := r.Header.Get("Authorization")
	if !assert.True(f.t, strings.HasPrefix(auth, "Bearer "), "an OAuth token is sent as a bearer token") {
		return
	}
	token := strings.TrimPrefix(auth, "Bearer ")
	var req struct {
		Query     string `json:"query"`
		Variables struct {
			First int     `json:"first"`
			After *string `json:"after"`
		} `json:"variables"`
	}
	if !assert.NoError(f.t, json.NewDecoder(r.Body).Decode(&req)) {
		return
	}
	assert.Contains(f.t, req.Query, "teams(first: $first, after: $after)")
	assert.Equal(f.t, 250, req.Variables.First, "the most Linear serves in one page")

	if code, ok := f.gqlError[token]; ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": nil, "errors": []any{map[string]any{
			"message": "nope " + token, "extensions": map[string]any{"code": code}}}})
		return
	}
	u, ok := f.users[token]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "Authentication required"}}})
		return
	}
	page := 0
	if req.Variables.After != nil {
		page, _ = strconv.Atoi(strings.TrimPrefix(*req.Variables.After, "cursor-"))
	}
	if fp, ok := f.failPage[token]; ok && fp[0] == page {
		http.Error(w, `{"errors":[{"message":"boom"}]}`, fp[1])
		return
	}
	start, end := page*f.perPage, (page+1)*f.perPage
	if start > len(u.teams) {
		start = len(u.teams)
	}
	if end > len(u.teams) {
		end = len(u.teams)
	}
	var nodes []map[string]any
	for _, tm := range u.teams[start:end] {
		nodes = append(nodes, map[string]any{"id": tm.id, "key": tm.key, "name": tm.key + " team"})
	}
	more := end < len(u.teams) || f.endless
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
		"organization": map[string]any{"id": u.org},
		"teams": map[string]any{"nodes": nodes, "pageInfo": map[string]any{
			"hasNextPage": more, "endCursor": "cursor-" + strconv.Itoa(page+1)}},
	}})
}

// fakeStore records what refreshes write.
type fakeStore struct {
	mu       sync.Mutex
	grants   map[string][]core.IntegrationAccessGrant // user -> grants
	subjects map[string]string
	replaces int
}

func newFakeStore() *fakeStore {
	return &fakeStore{grants: map[string][]core.IntegrationAccessGrant{}, subjects: map[string]string{}}
}

func (s *fakeStore) ReplaceIntegrationAccess(_ context.Context, userID, integrationID, subjectID string, _ time.Time, grants []core.IntegrationAccessGrant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if integrationID != IntegrationID {
		return errors.New("wrong integration")
	}
	s.replaces++
	s.grants[userID] = append([]core.IntegrationAccessGrant(nil), grants...)
	s.subjects[userID] = subjectID
	return nil
}

func (s *fakeStore) PruneIntegrationAccess(context.Context, time.Time) (int64, error) { return 0, nil }
func (s *fakeStore) ListIntegrationTriggerOwners(context.Context, string) ([]string, error) {
	return nil, nil
}
func (s *fakeStore) ClaimIntegrationAccessRefresh(context.Context, string, string, time.Time, time.Time, time.Time) (bool, error) {
	return true, nil
}
func (s *fakeStore) FinishIntegrationAccessRefresh(context.Context, string, string, time.Time, bool, string) error {
	return nil
}

func (s *fakeStore) snapshot(user string) ([]core.IntegrationAccessGrant, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.IntegrationAccessGrant(nil), s.grants[user]...), s.replaces
}

// fakeConns is each user's Linear connections, and each connection's token
// (a string) or the error opening it fails with.
type fakeConns struct {
	conns  map[string][]*core.Connection
	tokens map[string]any
	err    error
}

func (f *fakeConns) ListConnections(_ context.Context, userID, integrationID string) ([]*core.Connection, error) {
	if f.err != nil {
		return nil, f.err
	}
	if integrationID != IntegrationID {
		return nil, errors.New("wrong integration")
	}
	return f.conns[userID], nil
}

func (f *fakeConns) Token(_ context.Context, _, connectionID string) (vault.Secret, error) {
	switch v := f.tokens[connectionID].(type) {
	case string:
		return vault.NewSecret([]byte(v)), nil
	case error:
		return vault.Secret{}, v
	}
	return vault.Secret{}, &connections.Error{Code: connections.CodeNotFound, Message: "connection not found"}
}

func linearConn(id, org, status string) *core.Connection {
	return &core.Connection{ID: id, IntegrationID: IntegrationID, AuthKind: core.ConnectionAuthOAuth2,
		AccessMode: core.ConnectionAccessOwner, ExternalAccountID: &org, Status: status}
}

func newTestRefresher(lin *fakeLinear, store *fakeStore, conns *fakeConns, logs *bytes.Buffer) *Refresher {
	opts := Options{APIBaseURL: lin.srv.URL, HTTPClient: lin.srv.Client()}
	if logs != nil {
		opts.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return New(store, store, conns, conns, opts)
}

func grant(org, team, key string) core.IntegrationAccessGrant {
	return core.IntegrationAccessGrant{AccountKey: org, ResourceKey: team, ResourceLabel: key}
}

// One person in two workspaces: every team each connection can see is
// granted under that connection's own workspace, across pages, with no
// subject id (a Linear user id differs per workspace).
func TestRefreshCoversEveryActiveConnection(t *testing.T) {
	lin := newFakeLinear(t)
	lin.users["tok-a"] = fakeUser{org: "org-a", teams: []fakeTeam{{"t1", "ENG"}, {"t2", "OPS"}, {"t3", "SEC"}}}
	lin.users["tok-b"] = fakeUser{org: "org-b", teams: []fakeTeam{{"t9", "WEB"}}}
	store := newFakeStore()
	conns := &fakeConns{
		conns:  map[string][]*core.Connection{"alice": {linearConn("ca", "org-a", core.ConnectionStatusActive), linearConn("cb", "org-b", core.ConnectionStatusActive)}},
		tokens: map[string]any{"ca": "tok-a", "cb": "tok-b"},
	}
	r := newTestRefresher(lin, store, conns, nil)

	require.NoError(t, r.Refresh(context.Background(), "alice"))
	got, _ := store.snapshot("alice")
	assert.ElementsMatch(t, []core.IntegrationAccessGrant{
		grant("org-a", "t1", "ENG"), grant("org-a", "t2", "OPS"), grant("org-a", "t3", "SEC"), grant("org-b", "t9", "WEB"),
	}, got, "workspace A's three teams span two pages")
	assert.Equal(t, "", store.subjects["alice"])
}

// Each person's grants come from their OWN token: a private team appears
// only for its members, because Linear lists it only to them.
func TestRefreshIsPerPersonToken(t *testing.T) {
	lin := newFakeLinear(t)
	lin.users["tok-member"] = fakeUser{org: "org-a", teams: []fakeTeam{{"pub", "ENG"}, {"priv", "SEC"}}}
	lin.users["tok-other"] = fakeUser{org: "org-a", teams: []fakeTeam{{"pub", "ENG"}}}
	store := newFakeStore()
	conns := &fakeConns{
		conns: map[string][]*core.Connection{
			"member": {linearConn("c1", "org-a", core.ConnectionStatusActive)},
			"other":  {linearConn("c2", "org-a", core.ConnectionStatusActive)},
		},
		tokens: map[string]any{"c1": "tok-member", "c2": "tok-other"},
	}
	r := newTestRefresher(lin, store, conns, nil)
	require.NoError(t, r.Refresh(context.Background(), "member"))
	require.NoError(t, r.Refresh(context.Background(), "other"))
	member, _ := store.snapshot("member")
	other, _ := store.snapshot("other")
	assert.ElementsMatch(t, []core.IntegrationAccessGrant{grant("org-a", "pub", "ENG"), grant("org-a", "priv", "SEC")}, member)
	assert.Equal(t, []core.IntegrationAccessGrant{grant("org-a", "pub", "ENG")}, other)
}

// Removed from a team between refreshes: the next refresh replaces the set,
// so the team's grant is gone.
func TestRefreshDropsATeamThePersonLeft(t *testing.T) {
	lin := newFakeLinear(t)
	lin.users["tok"] = fakeUser{org: "org-a", teams: []fakeTeam{{"pub", "ENG"}, {"priv", "SEC"}}}
	store := newFakeStore()
	conns := &fakeConns{conns: map[string][]*core.Connection{"alice": {linearConn("c", "org-a", core.ConnectionStatusActive)}}, tokens: map[string]any{"c": "tok"}}
	r := newTestRefresher(lin, store, conns, nil)
	require.NoError(t, r.Refresh(context.Background(), "alice"))

	lin.mu.Lock()
	lin.users["tok"] = fakeUser{org: "org-a", teams: []fakeTeam{{"pub", "ENG"}}}
	lin.mu.Unlock()
	require.NoError(t, r.Refresh(context.Background(), "alice"))
	got, _ := store.snapshot("alice")
	assert.Equal(t, []core.IntegrationAccessGrant{grant("org-a", "pub", "ENG")}, got)
}

// A listing that cannot be completed is an error and writes nothing: the
// last snapshot stands until it ages out, never a smaller set. That holds
// for a failure halfway through paging, a GraphQL error at 200, a rate
// limit, a token that cannot be opened right now, and a connection list that
// cannot be read.
func TestIncompleteListingKeepsTheLastSnapshot(t *testing.T) {
	cases := map[string]func(lin *fakeLinear, conns *fakeConns){
		"second page fails":  func(lin *fakeLinear, _ *fakeConns) { lin.failPage["tok-a"] = [2]int{1, http.StatusInternalServerError} },
		"rate limited":       func(lin *fakeLinear, _ *fakeConns) { lin.failPage["tok-b"] = [2]int{0, http.StatusTooManyRequests} },
		"graphql error":      func(lin *fakeLinear, _ *fakeConns) { lin.gqlError["tok-b"] = "INTERNAL_SERVER_ERROR" },
		"token unavailable":  func(_ *fakeLinear, c *fakeConns) { c.tokens["cb"] = &connections.Error{Code: connections.CodeUnavailable, Message: "later"} },
		"connections unread": func(_ *fakeLinear, c *fakeConns) { c.err = errors.New("db down") },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			lin := newFakeLinear(t)
			lin.users["tok-a"] = fakeUser{org: "org-a", teams: []fakeTeam{{"t1", "ENG"}, {"t2", "OPS"}, {"t3", "SEC"}}}
			lin.users["tok-b"] = fakeUser{org: "org-b", teams: []fakeTeam{{"t9", "WEB"}}}
			store := newFakeStore()
			conns := &fakeConns{
				conns:  map[string][]*core.Connection{"alice": {linearConn("ca", "org-a", core.ConnectionStatusActive), linearConn("cb", "org-b", core.ConnectionStatusActive)}},
				tokens: map[string]any{"ca": "tok-a", "cb": "tok-b"},
			}
			r := newTestRefresher(lin, store, conns, nil)
			require.NoError(t, r.Refresh(context.Background(), "alice"))
			before, writes := store.snapshot("alice")
			require.Len(t, before, 4)

			breakIt(lin, conns)
			err := r.Refresh(context.Background(), "alice")
			require.Error(t, err)
			assert.False(t, IsPermanent(err), "transient: the grants are kept")
			after, afterWrites := store.snapshot("alice")
			assert.Equal(t, before, after)
			assert.Equal(t, writes, afterWrites, "nothing written")
		})
	}
}

// One dead connection contributes nothing while the others keep working:
// its workspace's grants are gone, the rest are refreshed, and the refresh
// succeeds. Dead is a connection marked for reconnecting, one whose token
// cannot be renewed or opened, one Linear refuses (401, or
// AUTHENTICATION_ERROR at any status), and one whose token is for another
// workspace than it records.
func TestOneDeadConnectionAmongSeveral(t *testing.T) {
	cases := map[string]func(lin *fakeLinear, conns *fakeConns){
		"needs reauth status": func(_ *fakeLinear, c *fakeConns) { c.conns["alice"][0].Status = core.ConnectionStatusNeedsReauth },
		"revoked status":      func(_ *fakeLinear, c *fakeConns) { c.conns["alice"][0].Status = core.ConnectionStatusRevoked },
		"refresh refused":     func(_ *fakeLinear, c *fakeConns) { c.tokens["ca"] = &connections.Error{Code: connections.CodeNeedsReauth} },
		"deleted meanwhile":   func(_ *fakeLinear, c *fakeConns) { delete(c.tokens, "ca") },
		"token rejected 401":  func(lin *fakeLinear, _ *fakeConns) { delete(lin.users, "tok-a") },
		"authentication error": func(lin *fakeLinear, _ *fakeConns) {
			lin.gqlError["tok-a"] = "AUTHENTICATION_ERROR"
		},
		"token for another workspace": func(lin *fakeLinear, _ *fakeConns) {
			lin.users["tok-a"] = fakeUser{org: "org-z", teams: []fakeTeam{{"z1", "ZZZ"}}}
		},
	}
	for name, kill := range cases {
		t.Run(name, func(t *testing.T) {
			lin := newFakeLinear(t)
			lin.users["tok-a"] = fakeUser{org: "org-a", teams: []fakeTeam{{"t1", "ENG"}}}
			lin.users["tok-b"] = fakeUser{org: "org-b", teams: []fakeTeam{{"t9", "WEB"}}}
			store := newFakeStore()
			conns := &fakeConns{
				conns:  map[string][]*core.Connection{"alice": {linearConn("ca", "org-a", core.ConnectionStatusActive), linearConn("cb", "org-b", core.ConnectionStatusActive)}},
				tokens: map[string]any{"ca": "tok-a", "cb": "tok-b"},
			}
			r := newTestRefresher(lin, store, conns, nil)
			require.NoError(t, r.Refresh(context.Background(), "alice"))

			kill(lin, conns)
			require.NoError(t, r.Refresh(context.Background(), "alice"))
			got, _ := store.snapshot("alice")
			assert.Equal(t, []core.IntegrationAccessGrant{grant("org-b", "t9", "WEB")}, got,
				"the dead connection's workspace is gone; the live one's stays")
		})
	}
}

// With no live connection left the failure is permanent and the grants are
// cleared: access that can no longer be confirmed is not kept.
func TestNoLiveConnectionIsPermanentAndClears(t *testing.T) {
	lin := newFakeLinear(t)
	lin.users["tok-a"] = fakeUser{org: "org-a", teams: []fakeTeam{{"t1", "ENG"}}}
	store := newFakeStore()
	conns := &fakeConns{
		conns:  map[string][]*core.Connection{"alice": {linearConn("ca", "org-a", core.ConnectionStatusActive)}},
		tokens: map[string]any{"ca": "tok-a"},
	}
	r := newTestRefresher(lin, store, conns, nil)
	require.NoError(t, r.Refresh(context.Background(), "alice"))

	delete(lin.users, "tok-a") // Linear now refuses the only token
	err := r.Refresh(context.Background(), "alice")
	require.ErrorIs(t, err, ErrNeedsReconnect)
	assert.True(t, IsPermanent(err))
	got, _ := store.snapshot("alice")
	assert.Empty(t, got)

	// No connection at all, or only ones that cannot route (an API key, a
	// grants-mode connection, no recorded workspace): not connected.
	apiKey := linearConn("k", "org-a", core.ConnectionStatusActive)
	apiKey.AuthKind = core.ConnectionAuthAPIKey
	granted := linearConn("g", "org-a", core.ConnectionStatusActive)
	granted.AccessMode = core.ConnectionAccessGrants
	noAccount := linearConn("n", "", core.ConnectionStatusActive)
	for name, list := range map[string][]*core.Connection{
		"none": nil, "unroutable only": {apiKey, granted, noAccount},
	} {
		conns.conns["bob"] = list
		err := r.Refresh(context.Background(), "bob")
		require.ErrorIs(t, err, ErrNotConnected, name)
		assert.True(t, IsPermanent(err), name)
	}
}

// A listing that never ends, or repeats its cursor, is an error, never a
// silently partial set.
func TestRefreshBoundsPagination(t *testing.T) {
	lin := newFakeLinear(t)
	lin.endless = true
	lin.users["tok"] = fakeUser{org: "org-a", teams: []fakeTeam{{"t1", "ENG"}}}
	store := newFakeStore()
	conns := &fakeConns{conns: map[string][]*core.Connection{"alice": {linearConn("c", "org-a", core.ConnectionStatusActive)}}, tokens: map[string]any{"c": "tok"}}
	r := newTestRefresher(lin, store, conns, nil)
	err := r.Refresh(context.Background(), "alice")
	require.Error(t, err)
	assert.False(t, IsPermanent(err))
	assert.Equal(t, maxPages, lin.calls)
	_, writes := store.snapshot("alice")
	assert.Zero(t, writes)
}

// No error and no log line ever carries a token, on any path.
func TestTokenNeverLeaks(t *testing.T) {
	const secret = "lin_oauth_SECRET_7f3a"
	lin := newFakeLinear(t)
	lin.users["live-"+secret] = fakeUser{org: "org-b", teams: []fakeTeam{{"t9", "WEB"}}}
	lin.gqlError["auth-"+secret] = "AUTHENTICATION_ERROR"
	lin.gqlError["gql-"+secret] = "INTERNAL_SERVER_ERROR"
	lin.users["fail-"+secret] = fakeUser{org: "org-c"}
	lin.failPage["fail-"+secret] = [2]int{0, http.StatusBadGateway}
	var logs bytes.Buffer
	store := newFakeStore()
	conns := &fakeConns{conns: map[string][]*core.Connection{}, tokens: map[string]any{}}
	r := newTestRefresher(lin, store, conns, &logs)
	for _, tok := range []string{"auth-", "gql-", "fail-", "rejected-"} {
		conns.conns["alice"] = []*core.Connection{linearConn("c1", "org-a", core.ConnectionStatusActive), linearConn("c2", "org-b", core.ConnectionStatusActive)}
		conns.tokens["c1"], conns.tokens["c2"] = tok+secret, "live-"+secret
		err := r.Refresh(context.Background(), "alice")
		if err != nil {
			assert.NotContains(t, err.Error(), secret, tok)
		}
	}
	assert.NotContains(t, logs.String(), secret)
	assert.NotEmpty(t, logs.String(), "the dead connections were logged")
}
