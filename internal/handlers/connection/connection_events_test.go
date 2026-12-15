// Copyright (c) 2025 Reliant Labs
package connection

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
)

// insertEvents adds n "sent" rows to a connection, as the resolver does, in
// run runID.
func (f *connectionFixture) insertEvents(t *testing.T, connID, userID, runID string, n int, at time.Time) {
	t.Helper()
	for i := 0; i < n; i++ {
		_, err := f.raw.Exec(`INSERT INTO connection_events (connection_id, user_id, kind, run_id, actor, at, host, method, outcome)
			VALUES ($1, $2, 'sent', $3, 'worker', $4, 'api.example.com', 'GET', 'sent')`, connID, userID, runID, at)
		require.NoError(t, err)
	}
}

func listEvents(t *testing.T, f *connectionFixture, ctx context.Context, req *reliantv1.ListConnectionEventsRequest) *reliantv1.ListConnectionEventsResponse {
	t.Helper()
	resp, err := f.svc.ListConnectionEvents(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	return resp.Msg
}

func TestListConnectionEvents_KeysetPaging(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	c := f.createKey(t, "alice", "http", "work")
	f.insertEvents(t, c.Id, "alice", "run-1", 7, time.Now())

	var ids []int64
	token := ""
	pages := 0
	for {
		req := &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: 3}
		if token != "" {
			req.PageToken = &token
		}
		resp := listEvents(t, f, alice, req)
		pages++
		for _, e := range resp.Events {
			ids = append(ids, e.Id)
		}
		if resp.NextPageToken == "" {
			break
		}
		require.Len(t, resp.Events, 3, "a full page when more remain")
		token = resp.NextPageToken
		require.Less(t, pages, 10)
	}
	require.Equal(t, 3, pages)
	require.Len(t, ids, 8, "created + seven sent")
	for i := 1; i < len(ids); i++ {
		require.Greater(t, ids[i-1], ids[i], "newest first, none repeated")
	}

	exact := listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: 8})
	require.Len(t, exact.Events, 8)
	require.Empty(t, exact.NextPageToken, "no next page when the last row fits exactly")
}

func TestListConnectionEvents_PageTokenCarriesOnlyAPosition(t *testing.T) {
	f := newConnectionFixture(t)
	c := f.createKey(t, "alice", "http", "work")
	other := f.createKey(t, "bob", "http", "bobs")
	f.insertEvents(t, c.Id, "alice", "r", 4, time.Now())
	f.insertEvents(t, other.Id, "bob", "r", 4, time.Now())

	first := listEvents(t, f, asConnUser("alice"), &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: 2})
	require.NotEmpty(t, first.NextPageToken)

	// Bob presenting Alice's token for Alice's connection is still refused:
	// the token decides no scope.
	_, err := f.svc.ListConnectionEvents(asConnUser("bob"), connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: 2, PageToken: &first.NextPageToken}))
	requireConnectCode(t, err, connect.CodeNotFound)
	// Nor does it carry across to another connection of the same caller: the
	// connection is the request's.
	got := listEvents(t, f, asConnUser("bob"), &reliantv1.ListConnectionEventsRequest{Id: other.Id, Limit: 100, PageToken: &first.NextPageToken})
	for _, e := range got.Events {
		require.Equal(t, other.Id, e.ConnectionId)
		require.Equal(t, "bob", e.UserId)
	}

	for _, bad := range []string{"!!!", "abc", "ZTE6", "ZTE6LTE", "ZTE6MA", fmt.Sprint(first.NextPageToken, "x")} {
		_, err := f.svc.ListConnectionEvents(asConnUser("alice"), connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: c.Id, PageToken: &bad}))
		requireConnectCode(t, err, connect.CodeInvalidArgument)
	}
}

func TestListConnectionEvents_FiltersAndFields(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	c := f.createKey(t, "alice", "http", "work")
	old := time.Now().Add(-48 * time.Hour)
	f.insertEvents(t, c.Id, "alice", "run-old", 2, old)
	f.insertEvents(t, c.Id, "alice", "run-new", 3, time.Now())

	byRun := "run-new"
	got := listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, RunId: &byRun})
	require.Len(t, got.Events, 3)
	e := got.Events[0]
	require.Equal(t, "sent", e.Kind)
	require.Equal(t, "api.example.com", e.Host)
	require.Equal(t, "GET", e.Method)
	require.Equal(t, "sent", e.Outcome)
	require.Equal(t, "run-new", e.RunId)

	got = listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Kinds: []string{"created"}})
	require.Len(t, got.Events, 1)

	got = listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Since: timestamppb.New(time.Now().Add(-time.Hour))})
	require.Len(t, got.Events, 4, "created and the three recent")

	for name, req := range map[string]*reliantv1.ListConnectionEventsRequest{
		"empty kind":    {Id: c.Id, Kinds: []string{""}},
		"too many kind": {Id: c.Id, Kinds: make([]string, 21)},
		"bad since":     {Id: c.Id, Since: &timestamppb.Timestamp{Seconds: 1 << 60}},
	} {
		_, err := f.svc.ListConnectionEvents(alice, connect.NewRequest(req))
		require.Error(t, err, name)
		requireConnectCode(t, err, connect.CodeInvalidArgument)
	}
}

// An org's connection: an admin as a person sees every member's rows, a
// member only their own.
func TestListConnectionEvents_OrgVisibilityThroughTheHandler(t *testing.T) {
	f := newConnectionFixture(t)
	roles := orgRoleMembership{"org-1": {"ada": "admin", "dana": "member", "erin": "member"}}
	as := func(user string, c auth.Credential) context.Context {
		return auth.WithCredential(authz.WithMembership(asConnUser(user), roles), c)
	}
	org := "org-1"
	made, err := f.svc.CreateApiKeyConnection(as("ada", auth.CredentialSession), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "org-bot", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "sk-org-secret-2"}, OwnerOrgId: &org, AllowedHosts: []string{"api.example.com"},
	}))
	require.NoError(t, err)
	id := made.Msg.Connection.Id
	f.insertEvents(t, id, "dana", "r1", 2, time.Now())
	f.insertEvents(t, id, "erin", "r2", 1, time.Now())

	list := func(ctx context.Context) (*connect.Response[reliantv1.ListConnectionEventsResponse], error) {
		return f.svc.ListConnectionEvents(ctx, connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: id, OwnerOrgId: &org}))
	}
	byUser := func(r *connect.Response[reliantv1.ListConnectionEventsResponse]) map[string]int {
		out := map[string]int{}
		for _, e := range r.Msg.Events {
			out[e.UserId]++
		}
		return out
	}

	r, err := list(as("ada", auth.CredentialSession))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"ada": 1, "dana": 2, "erin": 1}, byUser(r))

	r, err = list(as("dana", auth.CredentialSession))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"dana": 2}, byUser(r), "a member sees their own rows")

	r, err = list(as("ada", auth.CredentialAccessToken))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"ada": 1}, byUser(r), "an admin's agent credential sees only the admin's own rows")

	_, err = list(as("mallory", auth.CredentialSession))
	requireConnectCode(t, err, connect.CodePermissionDenied)
	_, err = list(context.Background())
	requireConnectCode(t, err, connect.CodeUnauthenticated)
}

// A page of 500 or more is a page of 500: the handler owns the cap, and says
// whether more remain.
func TestListConnectionEvents_LargeLimitsAreCappedAtFiveHundredWithAToken(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	c := f.createKey(t, "alice", "http", "work")
	_, err := f.raw.Exec(`INSERT INTO connection_events (connection_id, user_id, kind, actor, host, method, outcome)
		SELECT $1, 'alice', 'sent', 'worker', 'api.example.com', 'GET', 'sent' FROM generate_series(1, 650)`, c.Id)
	require.NoError(t, err)

	for _, limit := range []int32{500, 1000, 100000} {
		resp := listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: limit})
		require.Len(t, resp.Events, 500, "limit %d", limit)
		require.NotEmpty(t, resp.NextPageToken, "limit %d: more rows remain", limit)

		rest := listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: limit, PageToken: &resp.NextPageToken})
		require.Len(t, rest.Events, 151, "the remaining 150 sent rows and the creation row")
		require.Empty(t, rest.NextPageToken)
		require.Greater(t, resp.Events[len(resp.Events)-1].Id, rest.Events[0].Id)
	}

	one := listEvents(t, f, alice, &reliantv1.ListConnectionEventsRequest{Id: c.Id, Limit: 501})
	require.Len(t, one.Events, 500)
	require.NotEmpty(t, one.NextPageToken)
}

// The web Activity tab sends owner_org_id for every org connection. A live
// member who is not an admin gets their own rows; only a non-member is
// refused, and an outage is Unavailable, never a wider view.
func TestListConnectionEvents_AMemberOfTheOrgGetsTheirOwnRows(t *testing.T) {
	f := newConnectionFixture(t)
	roles := orgRoleMembership{"org-1": {"ada": "admin", "dana": "member", "erin": "member"}}
	as := func(user string, m authz.Membership) context.Context {
		return auth.WithCredential(authz.WithMembership(asConnUser(user), m), auth.CredentialSession)
	}
	org := "org-1"
	made, err := f.svc.CreateApiKeyConnection(as("ada", roles), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "org-bot", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "sk-org-secret-3"}, OwnerOrgId: &org, AllowedHosts: []string{"api.example.com"},
	}))
	require.NoError(t, err)
	id := made.Msg.Connection.Id
	f.insertEvents(t, id, "dana", "r1", 2, time.Now())
	f.insertEvents(t, id, "erin", "r2", 3, time.Now())

	list := func(ctx context.Context) (*connect.Response[reliantv1.ListConnectionEventsResponse], error) {
		return f.svc.ListConnectionEvents(ctx, connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: id, OwnerOrgId: &org}))
	}
	got, err := list(as("dana", roles))
	require.NoError(t, err, "a live member opening Activity on an org connection is not refused")
	require.Len(t, got.Msg.Events, 2)
	for _, e := range got.Msg.Events {
		require.Equal(t, "dana", e.UserId)
	}

	got, err = list(as("erin", roles))
	require.NoError(t, err)
	require.Len(t, got.Msg.Events, 3)

	_, err = list(as("mallory", roles))
	requireConnectCode(t, err, connect.CodePermissionDenied)

	_, err = list(as("dana", orgRoleOutage{roles}))
	requireConnectCode(t, err, connect.CodeUnavailable)
}

// orgRoleOutage names members but cannot read a role.
type orgRoleOutage struct{ orgRoleMembership }

func (orgRoleOutage) RoleFresh(context.Context, string, string) (string, bool, error) {
	return "", false, fmt.Errorf("control plane unreachable")
}
