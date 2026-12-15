// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Grants, access requests and the audit columns of a host-pinned connection,
// against a real database.

func pinnedConnection(t *testing.T, env *storetest.Env, user, name string) *core.Connection {
	t.Helper()
	c := newConnection(user, "http", name)
	c.AuthKind = core.ConnectionAuthAPIKey
	c.Scopes, c.Params = nil, nil
	c.AllowedHosts = []string{"api.example.com"}
	c.AccessMode = core.ConnectionAccessGrants
	require.NoError(t, store.InsertUserConnection(context.Background(), env.ORM, c, nil, event(core.ConnectionEventCreated, user)))
	return c
}

func accountWorkflow(id, digest string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: id, Digest: digest}
}

func projectWorkflow(project, path, digest string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: project, Path: path, Digest: digest}
}

func liveGrantCount(t *testing.T, env *storetest.Env, connID string) int {
	t.Helper()
	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_grants WHERE connection_id = $1 AND revoked_at IS NULL`, connID).Scan(&n))
	return n
}

func eventKinds(t *testing.T, env *storetest.Env, connID string) []string {
	t.Helper()
	evs, err := store.QueryConnectionEvents(context.Background(), env.ORM, core.ConnectionEventFilter{ConnectionID: connID, Limit: 0})
	require.NoError(t, err)
	var kinds []string
	for i := len(evs) - 1; i >= 0; i-- {
		kinds = append(kinds, evs[i].Kind)
	}
	return kinds
}

func TestConnectionHostsAndModeRoundTrip(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	pinned := pinnedConnection(t, env, "alice", "pinned")
	got, err := store.GetUserConnection(ctx, env.ORM, "alice", pinned.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com"}, got.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, got.AccessMode)

	legacy := newConnection("alice", "github", "legacy")
	require.NoError(t, store.InsertUserConnection(ctx, env.ORM, legacy, nil, event(core.ConnectionEventCreated, "alice")))
	got, err = store.GetUserConnection(ctx, env.ORM, "alice", legacy.ID)
	require.NoError(t, err)
	assert.Nil(t, got.AllowedHosts, "a connection made without hosts has none")
	assert.Equal(t, core.ConnectionAccessOwner, got.AccessMode, "the default access mode is the owner rule")
}

func TestConnectionHostsAndModeChecks(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	pinned := pinnedConnection(t, env, "alice", "pinned")

	_, err := env.SQL.Exec(`UPDATE connections SET allowed_hosts = '{}' WHERE id = $1`, pinned.ID)
	require.Error(t, err, "an empty host list is not a list")
	hosts := make([]string, 21)
	for i := range hosts {
		hosts[i] = "h" + string(rune('a'+i)) + ".example.com"
	}
	c := newConnection("alice", "http", "too-many")
	c.AllowedHosts = hosts
	require.Error(t, store.InsertUserConnection(context.Background(), env.ORM, c, nil, event(core.ConnectionEventCreated, "alice")))
	_, err = env.SQL.Exec(`UPDATE connections SET access_mode = 'everyone' WHERE id = $1`, pinned.ID)
	require.Error(t, err)
}

// Neither column is a field of core.ConnectionUpdate, and the generated
// update never rewrites them: the hosts a credential was pinned to at
// creation are the hosts it keeps.
func TestConnectionHostsAndModeAreImmutable(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	vaultKey(t, env)
	ctx := context.Background()
	owner := core.UserConnectionOwner("alice")

	pinned := pinnedConnection(t, env, "alice", "pinned")
	_, err := store.ReauthorizeOwnedConnection(ctx, env.ORM, owner, pinned.ID,
		core.ConnectionUpdate{AccountLabel: "relabelled", Scopes: []string{"x"}},
		[]core.ConnectionSecret{secret(core.SecretFieldAPIKey, "sealed-new")}, event(core.ConnectionEventReconnected, "alice"))
	require.NoError(t, err)
	got, err := store.GetUserConnection(ctx, env.ORM, "alice", pinned.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com"}, got.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, got.AccessMode)

	// The generated full-row update, handed a row that names other hosts and
	// the other mode, leaves both columns as stored.
	row, err := store.GetConnectionByID(ctx, env.ORM, pinned.ID)
	require.NoError(t, err)
	row.Name = "renamed through the generated update"
	row.AllowedHosts = []string{"evil.example.net"}
	row.AccessMode = core.ConnectionAccessOwner
	require.NoError(t, store.UpdateConnection(ctx, env.ORM, row))
	got, err = store.GetUserConnection(ctx, env.ORM, "alice", pinned.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed through the generated update", got.Name, "the update did write")
	assert.Equal(t, []string{"api.example.com"}, got.AllowedHosts)
	assert.Equal(t, core.ConnectionAccessGrants, got.AccessMode)
}

// Every other writer of the connections row (rename, default, test result,
// last-used, secrets, status, soft delete) leaves both columns as created.
func TestEveryConnectionWriterLeavesHostsAndModeAlone(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	vaultKey(t, env)
	ctx := context.Background()
	owner := core.UserConnectionOwner("alice")
	pinned := pinnedConnection(t, env, "alice", "pinned")
	assertPinned := func(step string) {
		t.Helper()
		var hosts string
		var mode string
		require.NoError(t, env.SQL.QueryRow(`SELECT allowed_hosts::text, access_mode FROM connections WHERE id = $1`, pinned.ID).Scan(&hosts, &mode), step)
		assert.Equal(t, "{api.example.com}", hosts, step)
		assert.Equal(t, core.ConnectionAccessGrants, mode, step)
	}

	require.NoError(t, store.RenameOwnedConnection(ctx, env.ORM, owner, pinned.ID, "renamed", event(core.ConnectionEventRenamed, "alice")))
	assertPinned("rename")
	require.ErrorIs(t, store.SetDefaultOwnedConnection(ctx, env.ORM, owner, pinned.ID, event(core.ConnectionEventDefaultChanged, "alice")), core.ErrConnectionPinnedNotDefault)
	assertPinned("refused set default")
	// Setting another connection as the default clears the flag on the others
	// through the same writer; the pinned row's columns stay as created.
	plain := newConnection("alice", "http", "plain")
	plain.AuthKind = core.ConnectionAuthAPIKey
	require.NoError(t, store.InsertUserConnection(ctx, env.ORM, plain, nil, event(core.ConnectionEventCreated, "alice")))
	require.NoError(t, store.SetDefaultOwnedConnection(ctx, env.ORM, owner, plain.ID, event(core.ConnectionEventDefaultChanged, "alice")))
	assertPinned("another connection made the default")
	require.NoError(t, store.RecordOwnedConnectionTestResult(ctx, env.ORM, owner, pinned.ID, "label", "sender"))
	assertPinned("test result")
	require.NoError(t, store.TouchOwnedConnectionUsed(ctx, env.ORM, owner, pinned.ID))
	assertPinned("touch used")
	require.NoError(t, store.ReplaceConnectionSecrets(ctx, env.ORM, pinned.ID, []core.ConnectionSecret{secret(core.SecretFieldAPIKey, "sealed")}, nil))
	assertPinned("replace secrets")
	require.NoError(t, store.MarkConnectionStatus(ctx, env.ORM, pinned.ID, core.ConnectionStatusNeedsReauth, "why"))
	assertPinned("mark status")
	require.NoError(t, store.SoftDeleteOwnedConnection(ctx, env.ORM, owner, pinned.ID, event(core.ConnectionEventDeleted, "alice")))
	assertPinned("soft delete")
}

func TestGrantCreateMatchAndList(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	g := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, g))
	assert.NotEmpty(t, g.ID)
	assert.False(t, g.CreatedAt.IsZero())

	attended := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}, GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, attended))
	project := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: projectWorkflow("p-1", "workflows/sync.yaml", "wfc1:ccc"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, project))

	m, err := store.MatchGrant(ctx, env.ORM, conn.ID, accountWorkflow("wf-1", "wfc1:aaa"))
	require.NoError(t, err)
	assert.Equal(t, g.ID, m.ID)
	assert.Equal(t, accountWorkflow("wf-1", "wfc1:aaa"), m.Principal)

	for name, p := range map[string]core.GrantPrincipal{
		"another digest":                  accountWorkflow("wf-1", "wfc1:bbb"),
		"another workflow":                accountWorkflow("wf-2", "wfc1:aaa"),
		"the project kind of the same id": projectWorkflow("wf-1", "wf-1", "wfc1:aaa"),
		"a project file, another path":    projectWorkflow("p-1", "workflows/other.yaml", "wfc1:ccc"),
		"a workflow with no digest":       accountWorkflow("wf-1", ""),
	} {
		_, err := store.MatchGrant(ctx, env.ORM, conn.ID, p)
		assert.ErrorIs(t, err, core.ErrGrantNotFound, name)
	}
	m, err = store.MatchGrant(ctx, env.ORM, conn.ID, projectWorkflow("p-1", "workflows/sync.yaml", "wfc1:ccc"))
	require.NoError(t, err)
	assert.Equal(t, project.ID, m.ID)
	m, err = store.MatchGrant(ctx, env.ORM, conn.ID, core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent})
	require.NoError(t, err)
	assert.Equal(t, attended.ID, m.ID)

	other := pinnedConnection(t, env, "alice", "other")
	_, err = store.MatchGrant(ctx, env.ORM, other.ID, accountWorkflow("wf-1", "wfc1:aaa"))
	assert.ErrorIs(t, err, core.ErrGrantNotFound, "a grant is for one connection")

	list, err := store.ListGrants(ctx, env.ORM, conn.ID, false)
	require.NoError(t, err)
	assert.Len(t, list, 3)

	assert.Equal(t, []string{core.ConnectionEventCreated, core.ConnectionEventGrantCreated, core.ConnectionEventGrantCreated, core.ConnectionEventGrantCreated}, eventKinds(t, env, conn.ID))
}

func TestGrantRejectsIncoherentPrincipals(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	for name, p := range map[string]core.GrantPrincipal{
		"a workflow with no source":         {Kind: core.GrantPrincipalWorkflow, WorkflowID: "wf", Digest: "d"},
		"an account workflow with a path":   {Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: "wf", Path: "p", Digest: "d"},
		"a project workflow with no path":   {Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: "p", Digest: "d"},
		"a workflow with no digest":         accountWorkflow("wf", ""),
		"an attended agent with a workflow": {Kind: core.GrantPrincipalAttendedAgent, WorkflowID: "wf"},
		"an unknown kind":                   {Kind: "service"},
	} {
		assert.Error(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: p, GrantedBy: "alice"}), name)
	}

	// The table refuses what the Go check would have, too.
	for name, stmt := range map[string]string{
		"attended agent with a digest": `INSERT INTO connection_grants (id, connection_id, principal_kind, definition_digest, granted_by) VALUES ('g1', $1, 'attended_agent', 'd', 'alice')`,
		"workflow with no source":      `INSERT INTO connection_grants (id, connection_id, principal_kind, workflow_id, definition_digest, granted_by) VALUES ('g2', $1, 'workflow', 'wf', 'd', 'alice')`,
		"workflow with an empty id":    `INSERT INTO connection_grants (id, connection_id, principal_kind, workflow_source, workflow_id, definition_digest, granted_by) VALUES ('g3', $1, 'workflow', 'account', '', 'd', 'alice')`,
		"project with a workflow id":   `INSERT INTO connection_grants (id, connection_id, principal_kind, workflow_source, workflow_id, project_id, path, definition_digest, granted_by) VALUES ('g4', $1, 'workflow', 'project', 'wf', 'p', 'a.yaml', 'd', 'alice')`,
		"revoked with no revoker":      `INSERT INTO connection_grants (id, connection_id, principal_kind, granted_by, revoked_at) VALUES ('g5', $1, 'attended_agent', 'alice', now())`,
	} {
		_, err := env.SQL.Exec(stmt, conn.ID)
		assert.Error(t, err, name)
	}
}

func TestGrantOneLivePerPrincipal(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	first := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, first))

	// Another digest of the same workflow is not a second grant.
	dup := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:bbb"), GrantedBy: "alice"}
	require.ErrorIs(t, store.CreateGrant(ctx, env.ORM, dup), core.ErrGrantLive)
	assert.Equal(t, 1, liveGrantCount(t, env, conn.ID))

	// An account workflow and a project file never collide, whatever their ids.
	require.NoError(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: projectWorkflow("wf-1", "wf-1", "wfc1:aaa"), GrantedBy: "alice"}))
	require.NoError(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}, GrantedBy: "alice"}))
	require.ErrorIs(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}, GrantedBy: "alice"}), core.ErrGrantLive)

	// The same workflow on another connection is its own grant.
	other := pinnedConnection(t, env, "alice", "other")
	require.NoError(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: other.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}))

	// Once revoked, the principal can be granted again.
	_, err := store.RevokeGrant(ctx, env.ORM, conn.ID, first.ID, "alice")
	require.NoError(t, err)
	require.NoError(t, store.CreateGrant(ctx, env.ORM, dup))
}

func TestGrantRevoke(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	g := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, g))

	_, err := store.RevokeGrant(ctx, env.ORM, "another-connection", g.ID, "bob")
	require.ErrorIs(t, err, core.ErrGrantNotFound, "a grant is revoked through its own connection")
	_, err = store.RevokeGrant(ctx, env.ORM, conn.ID, "no-such-grant", "bob")
	require.ErrorIs(t, err, core.ErrGrantNotFound)
	_, err = store.MatchGrant(ctx, env.ORM, conn.ID, g.Principal)
	require.NoError(t, err, "a refused revoke leaves the grant live")

	revoked, err := store.RevokeGrant(ctx, env.ORM, conn.ID, g.ID, "bob")
	require.NoError(t, err)
	require.NotNil(t, revoked.RevokedAt)
	assert.Equal(t, "bob", revoked.RevokedBy)
	_, err = store.MatchGrant(ctx, env.ORM, conn.ID, g.Principal)
	require.ErrorIs(t, err, core.ErrGrantNotFound, "a revoked grant matches nothing")

	again, err := store.RevokeGrant(ctx, env.ORM, conn.ID, g.ID, "carol")
	require.NoError(t, err, "revoking twice succeeds")
	assert.Equal(t, "bob", again.RevokedBy, "and keeps who ended it")
	assert.Equal(t, []string{core.ConnectionEventCreated, core.ConnectionEventGrantCreated, core.ConnectionEventGrantRevoked}, eventKinds(t, env, conn.ID),
		"the second revoke wrote no event")

	live, err := store.ListGrants(ctx, env.ORM, conn.ID, false)
	require.NoError(t, err)
	assert.Empty(t, live)
	all, err := store.ListGrants(ctx, env.ORM, conn.ID, true)
	require.NoError(t, err)
	assert.Len(t, all, 1)
}

func TestSupersedeGrantReplacesTheLiveVersion(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	v1 := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v1"), GrantedBy: "alice"}
	revoked, err := store.SupersedeGrant(ctx, env.ORM, v1)
	require.NoError(t, err)
	assert.Nil(t, revoked, "with nothing live it is a plain grant")

	v2 := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v2"), GrantedBy: "bob", RequestID: "req-1"}
	revoked, err = store.SupersedeGrant(ctx, env.ORM, v2)
	require.NoError(t, err)
	require.NotNil(t, revoked)
	assert.Equal(t, v1.ID, revoked.ID)
	assert.Equal(t, "bob", revoked.RevokedBy)

	_, err = store.MatchGrant(ctx, env.ORM, conn.ID, v1.Principal)
	assert.ErrorIs(t, err, core.ErrGrantNotFound, "the old version stops working")
	m, err := store.MatchGrant(ctx, env.ORM, conn.ID, v2.Principal)
	require.NoError(t, err)
	assert.Equal(t, v2.ID, m.ID)
	assert.Equal(t, "req-1", m.RequestID)
	assert.Equal(t, 1, liveGrantCount(t, env, conn.ID))

	// Another workflow's grant is not touched.
	other := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-2", "wfc1:x"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, other))
	_, err = store.SupersedeGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v3"), GrantedBy: "alice"})
	require.NoError(t, err)
	_, err = store.MatchGrant(ctx, env.ORM, conn.ID, other.Principal)
	require.NoError(t, err)

	assert.Equal(t, []string{
		core.ConnectionEventCreated,
		core.ConnectionEventGrantCreated,                                   // v1
		core.ConnectionEventGrantRevoked, core.ConnectionEventGrantCreated, // v2 replaces v1
		core.ConnectionEventGrantCreated,                                   // wf-2
		core.ConnectionEventGrantRevoked, core.ConnectionEventGrantCreated, // v3 replaces v2
	}, eventKinds(t, env, conn.ID), "each change writes its events in the same transaction")
}

// The revoke and the insert are one transaction: when the insert fails, the
// old grant is still live and no lifecycle event of the attempt survives.
func TestSupersedeGrantIsAtomic(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	v1 := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v1"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, v1))
	before := eventKinds(t, env, conn.ID)

	// A new grant reusing the old one's id fails on the primary key, after the
	// revoke has run.
	v2 := &core.ConnectionGrant{ID: v1.ID, ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v2"), GrantedBy: "alice"}
	_, err := store.SupersedeGrant(ctx, env.ORM, v2)
	require.Error(t, err)

	m, err := store.MatchGrant(ctx, env.ORM, conn.ID, v1.Principal)
	require.NoError(t, err, "the old version is still granted")
	assert.Nil(t, m.RevokedAt)
	assert.Equal(t, before, eventKinds(t, env, conn.ID), "the failed attempt left no event")
	assert.Equal(t, 1, liveGrantCount(t, env, conn.ID))

	// A supersede that fails validation touches nothing either.
	_, err = store.SupersedeGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", ""), GrantedBy: "alice"})
	require.Error(t, err)
	assert.Equal(t, 1, liveGrantCount(t, env, conn.ID))
}

func TestSupersedeGrantConcurrentApprovalsLeaveOneLive(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	require.NoError(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v0"), GrantedBy: "alice"}))

	const n = 6
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = store.SupersedeGrant(ctx, env.ORM, &core.ConnectionGrant{
				ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:v"+string(rune('1'+i))), GrantedBy: "alice"})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "approval %d", i)
	}
	assert.Equal(t, 1, liveGrantCount(t, env, conn.ID), "however they interleave, one version is live")
}

func TestGrantsAreDeletedWithTheirConnectionButEventsStay(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	g := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, g))
	req := &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: accountWorkflow("wf-2", "wfc1:bbb"), RequestedBy: "alice"}
	_, _, err := store.UpsertGrantRequest(ctx, env.ORM, req)
	require.NoError(t, err)
	eventsBefore := len(eventKinds(t, env, conn.ID))
	require.Greater(t, eventsBefore, 2)

	_, err = env.SQL.Exec(`DELETE FROM connections WHERE id = $1`, conn.ID)
	require.NoError(t, err)

	var grants, requests, events int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_grants WHERE connection_id = $1`, conn.ID).Scan(&grants))
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1`, conn.ID).Scan(&requests))
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id = $1`, conn.ID).Scan(&events))
	assert.Zero(t, grants)
	assert.Zero(t, requests)
	assert.Equal(t, eventsBefore, events, "the audit trail outlives the connection")
}

func TestGrantRequestsAreIdempotentWhilePending(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	file := func(wf core.GrantPrincipal, by, run string) (*core.ConnectionGrantRequest, bool) {
		r := &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: wf, RequestedBy: by, RunID: run}
		out, created, err := store.UpsertGrantRequest(ctx, env.ORM, r)
		require.NoError(t, err)
		return out, created
	}
	first, created := file(accountWorkflow("wf-1", "wfc1:aaa"), "alice", "run-1")
	require.True(t, created)
	assert.Equal(t, core.GrantRequestPending, first.Status)
	assert.NotEmpty(t, first.ID)
	assert.False(t, first.CreatedAt.IsZero())

	again, created := file(accountWorkflow("wf-1", "wfc1:aaa"), "bob", "run-2")
	assert.False(t, created, "the same version, still pending: the same request")
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, "alice", again.RequestedBy, "the first asker is kept")
	assert.Equal(t, "run-1", again.RunID)

	// A new version, another workflow and a project file are new requests.
	v2, created := file(accountWorkflow("wf-1", "wfc1:bbb"), "alice", "run-3")
	assert.True(t, created)
	assert.NotEqual(t, first.ID, v2.ID)
	_, created = file(accountWorkflow("wf-2", "wfc1:aaa"), "alice", "")
	assert.True(t, created)
	proj, created := file(projectWorkflow("p-1", "a.yaml", "wfc1:aaa"), "alice", "")
	assert.True(t, created)
	proj2, created := file(projectWorkflow("p-1", "a.yaml", "wfc1:aaa"), "alice", "")
	assert.False(t, created)
	assert.Equal(t, proj.ID, proj2.ID)

	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1`, conn.ID).Scan(&n))
	assert.Equal(t, 4, n)

	// Once decided, asking again files a fresh request.
	_, err := store.DecideGrantRequest(ctx, env.ORM, conn.ID, first.ID, core.GrantRequestDenied, "carol")
	require.NoError(t, err)
	fresh, created := file(accountWorkflow("wf-1", "wfc1:aaa"), "alice", "run-4")
	assert.True(t, created)
	assert.NotEqual(t, first.ID, fresh.ID)
}

func TestGrantRequestsConcurrentFilingIsOneRow(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	const n = 8
	ids := make([]string, n)
	created := make([]bool, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: accountWorkflow("wf-1", "wfc1:aaa"), RequestedBy: "alice"}
			out, c, err := store.UpsertGrantRequest(ctx, env.ORM, r)
			errs[i], created[i] = err, c
			if out != nil {
				ids[i] = out.ID
			}
		}()
	}
	wg.Wait()
	winners := 0
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i], "every caller sees the one request")
		if created[i] {
			winners++
		}
	}
	assert.Equal(t, 1, winners)
	assert.Equal(t, 1, countKind(t, env, conn.ID, core.ConnectionEventGrantRequested), "and one event")
}

func countKind(t *testing.T, env *storetest.Env, connID, kind string) int {
	t.Helper()
	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = $2`, connID, kind).Scan(&n))
	return n
}

func TestGrantRequestDecisionAndList(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	other := pinnedConnection(t, env, "alice", "other")

	var ids []string
	for i, c := range []string{conn.ID, conn.ID, other.ID} {
		r := &core.ConnectionGrantRequest{ConnectionID: c, Workflow: accountWorkflow("wf-"+string(rune('a'+i)), "wfc1:x"), RequestedBy: "alice", RunID: "run"}
		out, _, err := store.UpsertGrantRequest(ctx, env.ORM, r)
		require.NoError(t, err)
		ids = append(ids, out.ID)
	}

	decided, err := store.DecideGrantRequest(ctx, env.ORM, conn.ID, ids[0], core.GrantRequestApproved, "carol")
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestApproved, decided.Status)
	assert.Equal(t, "carol", decided.DecidedBy)
	require.NotNil(t, decided.DecidedAt)

	_, err = store.DecideGrantRequest(ctx, env.ORM, conn.ID, ids[0], core.GrantRequestDenied, "dave")
	require.ErrorIs(t, err, core.ErrGrantRequestNotPending, "a request is decided once")
	_, err = store.DecideGrantRequest(ctx, env.ORM, conn.ID, "no-such-request", core.GrantRequestDenied, "dave")
	require.ErrorIs(t, err, core.ErrGrantRequestNotFound)
	_, err = store.DecideGrantRequest(ctx, env.ORM, conn.ID, ids[1], core.GrantRequestPending, "dave")
	require.Error(t, err, "pending is not a decision")
	got, err := store.GetGrantRequest(ctx, env.ORM, conn.ID, ids[0])
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestApproved, got.Status, "the refused decisions changed nothing")
	assert.Equal(t, 0, countKind(t, env, conn.ID, core.ConnectionEventGrantDenied))

	_, err = store.DecideGrantRequest(ctx, env.ORM, conn.ID, ids[1], core.GrantRequestDenied, "carol")
	require.NoError(t, err)
	assert.Equal(t, 1, countKind(t, env, conn.ID, core.ConnectionEventGrantDenied))

	pending, err := store.ListGrantRequests(ctx, env.ORM, core.GrantRequestFilter{ConnectionIDs: []string{conn.ID, other.ID}, Status: core.GrantRequestPending})
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, ids[2], pending[0].ID)

	mine, err := store.ListGrantRequests(ctx, env.ORM, core.GrantRequestFilter{ConnectionIDs: []string{conn.ID}})
	require.NoError(t, err)
	require.Len(t, mine, 2)
	assert.Equal(t, ids[1], mine[0].ID, "newest first")

	page1, err := store.ListGrantRequests(ctx, env.ORM, core.GrantRequestFilter{ConnectionIDs: []string{conn.ID, other.ID}, Limit: 2})
	require.NoError(t, err)
	require.Len(t, page1, 2)
	page2, err := store.ListGrantRequests(ctx, env.ORM, core.GrantRequestFilter{ConnectionIDs: []string{conn.ID, other.ID}, Limit: 2, BeforeCreatedAt: page1[1].CreatedAt, BeforeID: page1[1].ID})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.Equal(t, ids[0], page2[0].ID)
}

func TestConnectionEventAuditColumns(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	p := accountWorkflow("wf-1", "wfc1:aaa")
	id, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{
		ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventSent, Actor: "worker", RunID: "run-1",
		Host: "api.example.com", Method: "POST", Outcome: core.ConnectionOutcomeSent, GrantID: "g-1", Principal: &p,
	})
	require.NoError(t, err)
	require.NotZero(t, id)

	evs, err := store.QueryConnectionEvents(ctx, env.ORM, core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, evs, 1)
	ev := evs[0]
	assert.Equal(t, id, ev.ID)
	assert.Equal(t, "api.example.com", ev.Host)
	assert.Equal(t, "POST", ev.Method)
	assert.Equal(t, core.ConnectionOutcomeSent, ev.Outcome)
	assert.Equal(t, "g-1", ev.GrantID)
	assert.Zero(t, ev.HTTPStatus, "the status is filled in once the response arrives")
	require.NotNil(t, ev.Principal)
	assert.Equal(t, p, *ev.Principal)

	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, id, 201))
	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, id+1000, 500), "an unknown id is not an error")
	evs, err = store.QueryConnectionEvents(ctx, env.ORM, core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, 201, evs[0].HTTPStatus)
	assert.Equal(t, "api.example.com", evs[0].Host, "only the status changed")

	// An event that carries none of the new fields reads back with none, and
	// the older writer keeps working.
	require.NoError(t, store.AppendConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventUsed, Actor: "worker"}))
	evs, err = store.QueryConnectionEvents(ctx, env.ORM, core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, core.ConnectionEvent{ID: evs[0].ID, ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventUsed, Actor: "worker", At: evs[0].At}, evs[0])
}

func TestQueryConnectionEventsFiltersAndPages(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	other := pinnedConnection(t, env, "alice", "other")

	add := func(c *core.Connection, user, kind, run string) int64 {
		id, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: c.ID, UserID: user, Kind: kind, Actor: "worker", RunID: run})
		require.NoError(t, err)
		return id
	}
	a := add(conn, "alice", core.ConnectionEventUsed, "run-1")
	b := add(conn, "bob", core.ConnectionEventDenied, "run-1")
	c := add(conn, "bob", core.ConnectionEventSent, "run-2")
	d := add(conn, "alice", core.ConnectionEventSent, "")
	add(other, "alice", core.ConnectionEventUsed, "run-1")

	ids := func(f core.ConnectionEventFilter) []int64 {
		f.ConnectionID = conn.ID
		evs, err := store.QueryConnectionEvents(ctx, env.ORM, f)
		require.NoError(t, err)
		var out []int64
		for _, e := range evs {
			out = append(out, e.ID)
		}
		return out
	}
	assert.Equal(t, []int64{d, c, b, a}, ids(core.ConnectionEventFilter{Kinds: nil, Limit: 10})[:4])
	assert.Equal(t, []int64{b, a}, ids(core.ConnectionEventFilter{RunID: "run-1"}))
	assert.Equal(t, []int64{d, c}, ids(core.ConnectionEventFilter{Kinds: []string{core.ConnectionEventSent}}))
	assert.Equal(t, []int64{c, b}, ids(core.ConnectionEventFilter{UserID: "bob"}))
	assert.Equal(t, []int64{c}, ids(core.ConnectionEventFilter{UserID: "bob", Kinds: []string{core.ConnectionEventSent}}))
	assert.Empty(t, ids(core.ConnectionEventFilter{RunID: "no-such-run"}))
	future := time.Now().Add(time.Hour)
	assert.Empty(t, ids(core.ConnectionEventFilter{Since: &future}))
	past := time.Now().Add(-time.Hour)
	assert.Len(t, ids(core.ConnectionEventFilter{Since: &past, RunID: "run-1"}), 2)

	// Keyset paging: each page continues from the last id of the one before.
	var seen []int64
	var cursor int64
	for range 10 {
		page := ids(core.ConnectionEventFilter{Limit: 2, BeforeID: cursor})
		if len(page) == 0 {
			break
		}
		assert.LessOrEqual(t, len(page), 2)
		seen = append(seen, page...)
		cursor = page[len(page)-1]
	}
	assert.Equal(t, 5, len(seen), "the creation event and the four added, each once")
	assert.Equal(t, d, seen[0])
}

func TestPruneConnectionEvents(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	for range 7 {
		_, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventUsed, Actor: "worker"})
		require.NoError(t, err)
	}
	_, err := env.SQL.Exec(`UPDATE connection_events SET at = now() - interval '401 days' WHERE connection_id = $1 AND id % 2 = 0`, conn.ID)
	require.NoError(t, err)
	var old, total int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FILTER (WHERE at < now() - interval '400 days'), count(*) FROM connection_events WHERE connection_id = $1`, conn.ID).Scan(&old, &total))
	require.Positive(t, old)
	require.Less(t, old, total)

	n, err := store.PruneConnectionEvents(ctx, env.ORM, time.Now().Add(-400*24*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, old, n)
	var left int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id = $1`, conn.ID).Scan(&left))
	assert.Equal(t, total-old, left)

	n, err = store.PruneConnectionEvents(ctx, env.ORM, time.Now().Add(-400*24*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, n)
}

// A grant is for a live grants-mode connection, checked inside the grant's
// own transaction.
func TestGrantsNeedALiveGrantsModeConnection(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	legacy := newConnection("alice", "github", "legacy")
	require.NoError(t, store.InsertUserConnection(ctx, env.ORM, legacy, nil, event(core.ConnectionEventCreated, "alice")))
	g := &core.ConnectionGrant{ConnectionID: legacy.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}
	require.ErrorIs(t, store.CreateGrant(ctx, env.ORM, g), core.ErrGrantConnectionNotGrantsMode)
	_, err := store.SupersedeGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: legacy.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"})
	require.ErrorIs(t, err, core.ErrGrantConnectionNotGrantsMode)

	require.ErrorIs(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: "no-such-connection", Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}),
		core.ErrGrantConnectionNotGrantsMode)

	pinned := pinnedConnection(t, env, "alice", "pinned")
	require.NoError(t, store.SoftDeleteConnection(ctx, env.ORM, "alice", pinned.ID, event(core.ConnectionEventDeleted, "alice")))
	require.ErrorIs(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: pinned.ID, Principal: accountWorkflow("wf-1", "wfc1:aaa"), GrantedBy: "alice"}),
		core.ErrGrantConnectionNotGrantsMode, "a deleted connection takes no grant")

	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_grants`).Scan(&n))
	assert.Zero(t, n)
	assert.Zero(t, countKind(t, env, legacy.ID, core.ConnectionEventGrantCreated), "and a refused grant leaves no event")
}

// A caller that has scoped itself to its connections reads and decides only
// those connections' requests, whatever request id it names.
func TestGrantRequestsAreScopedToTheirConnection(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mine := pinnedConnection(t, env, "alice", "mine")
	theirs := pinnedConnection(t, env, "bob", "theirs")

	file := func(c *core.Connection, wf string) *core.ConnectionGrantRequest {
		r := &core.ConnectionGrantRequest{ConnectionID: c.ID, Workflow: accountWorkflow(wf, "wfc1:aaa"), RequestedBy: "alice"}
		out, _, err := store.UpsertGrantRequest(ctx, env.ORM, r)
		require.NoError(t, err)
		return out
	}
	mineReq, theirsReq := file(mine, "wf-1"), file(theirs, "wf-2")

	_, err := store.GetGrantRequest(ctx, env.ORM, mine.ID, theirsReq.ID)
	require.ErrorIs(t, err, core.ErrGrantRequestNotFound, "another connection's request is not found")
	_, err = store.DecideGrantRequest(ctx, env.ORM, mine.ID, theirsReq.ID, core.GrantRequestApproved, "alice")
	require.ErrorIs(t, err, core.ErrGrantRequestNotFound)
	got, err := store.GetGrantRequest(ctx, env.ORM, theirs.ID, theirsReq.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestPending, got.Status, "the refused decision changed nothing")
	assert.Zero(t, countKind(t, env, theirs.ID, core.ConnectionEventGrantDenied))

	_, err = store.DecideGrantRequest(ctx, env.ORM, mine.ID, mineReq.ID, core.GrantRequestApproved, "alice")
	require.NoError(t, err)
}

// With no connection named, the list is empty: it is never every tenant's.
func TestListGrantRequestsNeedsConnections(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	_, _, err := store.UpsertGrantRequest(ctx, env.ORM, &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: accountWorkflow("wf-1", "wfc1:aaa"), RequestedBy: "alice"})
	require.NoError(t, err)

	for _, f := range []core.GrantRequestFilter{
		{},
		{ConnectionIDs: []string{}},
		{Status: core.GrantRequestPending},
		{Limit: 500},
	} {
		got, err := store.ListGrantRequests(ctx, env.ORM, f)
		require.NoError(t, err)
		assert.NotNil(t, got)
		assert.Empty(t, got, "%+v", f)
	}
	got, err := store.ListGrantRequests(ctx, env.ORM, core.GrantRequestFilter{ConnectionIDs: []string{conn.ID}})
	require.NoError(t, err)
	assert.Len(t, got, 1)
}

func TestGrantProjectPathsAreCanonical(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	for _, path := range []string{"./wf/x.yaml", "wf/../wf/x.yaml", "/etc/x.yaml", `wf\x.yaml`, "../x.yaml", "wf//x.yaml", "wf/x.yaml/", "wf/..", ".", ".."} {
		g := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: projectWorkflow("p-1", path, "wfc1:aaa"), GrantedBy: "alice"}
		assert.Error(t, store.CreateGrant(ctx, env.ORM, g), "grant %q", path)
		_, _, err := store.UpsertGrantRequest(ctx, env.ORM, &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: projectWorkflow("p-1", path, "wfc1:aaa"), RequestedBy: "alice"})
		assert.Error(t, err, "request %q", path)
		_, err = store.MatchGrant(ctx, env.ORM, conn.ID, projectWorkflow("p-1", path, "wfc1:aaa"))
		assert.ErrorIs(t, err, core.ErrGrantNotFound, "match %q", path)
	}
	require.NoError(t, store.CreateGrant(ctx, env.ORM, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: projectWorkflow("p-1", "wf/x.yaml", "wfc1:aaa"), GrantedBy: "alice"}))
}

// The status of a "sent" row is filled in once; nothing else is rewritten.
func TestUpdateConnectionEventStatusOnlyFillsASentRow(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")

	status := func(id int64) *int {
		var s *int
		require.NoError(t, env.SQL.QueryRow(`SELECT http_status FROM connection_events WHERE id = $1`, id).Scan(&s))
		return s
	}
	sent, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventSent, Actor: "worker"})
	require.NoError(t, err)
	used, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: conn.ID, UserID: "alice", Kind: core.ConnectionEventUsed, Actor: "worker"})
	require.NoError(t, err)

	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, used, 200))
	assert.Nil(t, status(used), "another kind of row is never given a status")

	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, sent, 201))
	require.NotNil(t, status(sent))
	assert.Equal(t, 201, *status(sent))
	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, sent, 500))
	assert.Equal(t, 201, *status(sent), "a recorded status is final")
}

// A connection with allowed hosts is never an integration's default: not by
// being the first of its kind, and not when asked for.
func TestPinnedConnectionIsNeverTheDefault(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	vaultKey(t, env)
	ctx := context.Background()
	owner := core.UserConnectionOwner("alice")

	pinned := pinnedConnection(t, env, "alice", "pinned")
	assert.False(t, pinned.IsDefault, "a pinned first connection is not the default")
	require.ErrorIs(t, store.SetDefaultOwnedConnection(ctx, env.ORM, owner, pinned.ID, event(core.ConnectionEventDefaultChanged, "alice")), core.ErrConnectionPinnedNotDefault)

	plain := newConnection("alice", "http", "plain")
	plain.AuthKind = core.ConnectionAuthAPIKey
	require.NoError(t, store.InsertUserConnection(ctx, env.ORM, plain, nil, event(core.ConnectionEventCreated, "alice")))
	assert.True(t, plain.IsDefault, "an unpinned connection is still the default when there is none")

	again := pinnedConnection(t, env, "alice", "pinned again")
	assert.False(t, again.IsDefault)
	require.ErrorIs(t, store.SetDefaultOwnedConnection(ctx, env.ORM, owner, again.ID, event(core.ConnectionEventDefaultChanged, "alice")), core.ErrConnectionPinnedNotDefault)

	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connections WHERE user_id = 'alice' AND is_default AND id = $1`, plain.ID).Scan(&n))
	assert.Equal(t, 1, n, "the unpinned default stayed the default")
	evs := eventKinds(t, env, pinned.ID)
	assert.NotContains(t, evs, core.ConnectionEventDefaultChanged, "a refused change records nothing")
}

// Only a pasted credential can be grants-mode: an OAuth connection's refreshes
// are not audited, so inserting one with the mode is refused and stores nothing.
func TestGrantsModeIsOnlyForPastedKeys(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	vaultKey(t, env)
	ctx := context.Background()

	for _, kind := range []string{core.ConnectionAuthOAuth2, core.ConnectionAuthNone} {
		c := newConnection("alice", "github", "oauth-"+kind)
		c.AuthKind = kind
		c.AccessMode = core.ConnectionAccessGrants
		c.AllowedHosts = []string{"api.example.com"}
		require.ErrorIs(t, store.InsertUserConnection(ctx, env.ORM, c, nil, event(core.ConnectionEventCreated, "alice")), core.ErrGrantsModeNeedsPastedKey, kind)
	}
	var n int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connections WHERE user_id = 'alice'`).Scan(&n))
	assert.Zero(t, n, "nothing was stored")

	pinnedConnection(t, env, "alice", "api key")
	basic := newConnection("alice", "http", "basic")
	basic.AuthKind, basic.Scopes, basic.Params = core.ConnectionAuthBasic, nil, nil
	basic.AllowedHosts, basic.AccessMode = []string{"api.example.com"}, core.ConnectionAccessGrants
	require.NoError(t, store.InsertUserConnection(ctx, env.ORM, basic, nil, event(core.ConnectionEventCreated, "alice")))
}
