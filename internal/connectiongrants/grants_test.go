// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func reasonOf(err error) string {
	r, _ := svcerr.ReasonOf(err)
	return r
}

func requireCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, want, svcerr.Code(err), "%v", err)
}

// An org admin, signed in as a person, grants a shared workflow; the grant is
// bound to the digest the server computed, and the grant is live.
func TestGrantWorkflowBindsTheServersDigest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)

	prev, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	require.NoError(t, err)
	require.NotNil(t, prev)
	require.NotEmpty(t, pv.Closure.Digest)

	g, err := f.svc.GrantWorkflow(f.person("ada"), f.access("ada"), conn.ID, connectiongrants.Grant{Principal: account(d.ID), ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	assert.Equal(t, pv.Closure.Digest, g.Principal.Digest)
	assert.Equal(t, "ada", g.GrantedBy)
	got, err := f.matchGrant(conn.ID, g.Principal)
	require.NoError(t, err)
	assert.Equal(t, g.ID, got.ID)
}

func (f *fixture) matchGrant(connID string, p core.GrantPrincipal) (*core.ConnectionGrant, error) {
	return f.svc.MatchForTest(context.Background(), connID, p)
}

// A workflow edited after the administrator reviewed it is not granted: the
// refusal carries connection_grant_digest_changed.
func TestGrantWorkflowRefusesAWorkflowChangedSinceReview(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	require.NoError(t, err)

	f.editDraft(d.ID, workflowYAML("crm-sync", conn.ID)+"# edited\n")
	_, err = f.svc.GrantWorkflow(f.person("ada"), f.access("ada"), conn.ID, connectiongrants.Grant{Principal: account(d.ID), ReviewedDigest: pv.Closure.Digest})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonDigestChanged, reasonOf(err))
	grants, err := f.svc.ListGrantsForTest(context.Background(), conn.ID)
	require.NoError(t, err)
	assert.Empty(t, grants, "nothing is granted on a refusal")
}

// Only an owner or admin of the CONNECTION's organization, signed in as a
// person, grants, revokes or switches the attended agent on. A member, an
// admin of another org, and any credential an agent can hold are refused;
// the personal connection's owner may; a stranger finds nothing.
func TestGrantsAreAdminAndPersonOnly(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	mine := f.connection("", "mel", "Mine")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	own := f.draft("mel", "", "own", workflowYAML("own", mine.ID), false)

	grant := func(ctx context.Context, user, connID string, p core.GrantPrincipal) error {
		_, err := f.grantNow(ctx, f.access(user), connID, p)
		return err
	}
	// A member of the org.
	requireCode(t, grant(f.person("mel"), "mel", conn.ID, account(d.ID)), connect.CodePermissionDenied)
	// Another org's admin, whose own membership of org A is only "member".
	requireCode(t, grant(f.person("bob"), "bob", conn.ID, account(d.ID)), connect.CodePermissionDenied)
	// The admin through every credential software can hold: human_only.
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		err := grant(f.as("ada", c), "ada", conn.ID, account(d.ID))
		requireCode(t, err, connect.CodePermissionDenied)
		assert.Equal(t, "human_only", reasonOf(err), "%v", c)
	}
	// And revoking, and the attended agent, the same.
	_, err := f.svc.SetAttendedAgentAccess(f.as("ada", auth.CredentialAccessToken), f.access("ada"), conn.ID, true)
	assert.Equal(t, "human_only", reasonOf(err))
	_, err = f.svc.RevokeGrant(f.as("ada", auth.CredentialAccessToken), f.access("ada"), conn.ID, "g")
	assert.Equal(t, "human_only", reasonOf(err))

	// The person who is an admin may.
	require.NoError(t, grant(f.person("ada"), "ada", conn.ID, account(d.ID)))
	// A personal connection: its owner may, anyone else finds no connection,
	// an agent credential is refused.
	require.NoError(t, grant(f.person("mel"), "mel", mine.ID, account(own.ID)))
	requireCode(t, grant(f.person("wes"), "wes", mine.ID, account(own.ID)), connect.CodeNotFound)
	requireCode(t, grant(f.person("ada"), "ada", mine.ID, account(own.ID)), connect.CodeNotFound)
	err = grant(f.as("mel", auth.CredentialAccessToken), "mel", mine.ID, account(own.ID))
	assert.Equal(t, "human_only", reasonOf(err))
}

<<<<<<< HEAD
=======
func TestPersonalGrantAndRequestListsArePersonOnly(t *testing.T) {
	f := newFixture(t)
	conn := f.connection("", "mel", "Mine")
	a := f.access("mel")
	ctx := f.person("mel")
	d := f.draft("mel", "", "own", workflowYAML("own", conn.ID), false)
	_, err := f.svc.RequestAccess(ctx, a, conn.ID, account(d.ID), "")
	require.NoError(t, err)
	_, err = f.svc.SetAttendedAgentAccess(ctx, a, conn.ID, true)
	require.NoError(t, err)

	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, grants, err := f.svc.ListGrants(f.as("mel", c), a, conn.ID, false)
		requireCode(t, err, connect.CodePermissionDenied)
		assert.Equal(t, "human_only", reasonOf(err), "%v", c)
		assert.Empty(t, grants)
		for _, id := range []string{conn.ID, ""} {
			requests, connections, err := f.svc.ListRequests(f.as("mel", c), a, connectiongrants.RequestFilter{ConnectionID: id})
			requireCode(t, err, connect.CodePermissionDenied)
			assert.Equal(t, "human_only", reasonOf(err), "%v, connection %q", c, id)
			assert.Empty(t, requests)
			assert.Empty(t, connections)
		}
	}

	_, grants, err := f.svc.ListGrants(ctx, a, conn.ID, false)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	for _, id := range []string{conn.ID, ""} {
		requests, connections, err := f.svc.ListRequests(ctx, a, connectiongrants.RequestFilter{ConnectionID: id})
		require.NoError(t, err)
		require.Len(t, requests, 1)
		require.Contains(t, connections, conn.ID)
	}
}

>>>>>>> refs/remotes/origin/main
// A membership lookup that cannot answer is Unavailable, never an allow.
func TestGrantsFailClosedOnAMembershipOutage(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("ada", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	ctx := f.person("ada")
	ctx = connectiongrants.WithMembership(ctx, outage{})
	_, err := f.grantNow(ctx, f.access("ada"), conn.ID, account(d.ID))
	requireCode(t, err, connect.CodeUnavailable)
	_, err = f.svc.RequestAccess(ctx, f.access("ada"), conn.ID, account(d.ID), "")
	requireCode(t, err, connect.CodeUnavailable)
	_, _, err = f.svc.ListGrants(ctx, f.access("ada"), conn.ID, false)
	requireCode(t, err, connect.CodeUnavailable)
}

// The organization is the connection's own, never the request's: naming
// another organization (or none, for an org connection) finds no connection,
// and one org's admin cannot revoke, list or grant on another org's
// connection by id.
func TestOrganizationScopeComesFromTheConnection(t *testing.T) {
	f := newFixture(t)
	connA := f.connection(orgA, "ada", "A's")
	connB := f.connection(orgB, "bob", "B's")
	d := f.draft("ada", orgA, "crm-sync", workflowYAML("crm-sync", connA.ID), true)
	g, err := f.grantNow(f.person("ada"), f.access("ada"), connA.ID, account(d.ID))
	require.NoError(t, err)

	// bob administers org B only: org A's connection and grant are not his.
	_, err = f.svc.RevokeGrant(f.person("bob"), f.access("bob"), connA.ID, g.ID)
	requireCode(t, err, connect.CodePermissionDenied)
	// A grant id of A's connection, offered with B's connection.
	_, err = f.svc.RevokeGrant(f.person("bob"), f.access("bob"), connB.ID, g.ID)
	requireCode(t, err, connect.CodeNotFound)
	// ada, who administers A, with B's connection id and A's hint: not found.
	hint := connectiongrants.Access{Caller: "ada", OrgHint: orgA}
	_, _, err = f.svc.ListGrants(f.person("ada"), hint, connB.ID, false)
	requireCode(t, err, connect.CodeNotFound)
	// A mismatched hint on her own connection is not found either.
	_, _, err = f.svc.ListGrants(f.person("ada"), connectiongrants.Access{Caller: "ada", OrgHint: orgB}, connA.ID, false)
	requireCode(t, err, connect.CodeNotFound)
	// And the grant stays live: nobody revoked it.
	got, err := f.matchGrant(connA.ID, g.Principal)
	require.NoError(t, err)
	assert.Nil(t, got.RevokedAt)
	// Her own revoke works, once; a second is idempotent.
	_, err = f.svc.RevokeGrant(f.person("ada"), f.access("ada"), connA.ID, g.ID)
	require.NoError(t, err)
	_, err = f.svc.RevokeGrant(f.person("ada"), f.access("ada"), connA.ID, g.ID)
	require.NoError(t, err)
	_, err = f.matchGrant(connA.ID, g.Principal)
	require.ErrorIs(t, err, core.ErrGrantNotFound)
}

// The attended agent is switched on and off by an admin, idempotently.
func TestSetAttendedAgentAccess(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	ctx, a := f.person("ada"), f.access("ada")
	g, err := f.svc.SetAttendedAgentAccess(ctx, a, conn.ID, true)
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.Equal(t, core.GrantPrincipalAttendedAgent, g.Principal.Kind)
	again, err := f.svc.SetAttendedAgentAccess(ctx, a, conn.ID, true)
	require.NoError(t, err)
	assert.Equal(t, g.ID, again.ID, "turning it on twice is one grant")
	off, err := f.svc.SetAttendedAgentAccess(ctx, a, conn.ID, false)
	require.NoError(t, err)
	assert.Nil(t, off)
	_, err = f.matchGrant(conn.ID, core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent})
	require.ErrorIs(t, err, core.ErrGrantNotFound)
	off, err = f.svc.SetAttendedAgentAccess(ctx, a, conn.ID, false)
	require.NoError(t, err)
	assert.Nil(t, off, "turning it off twice is fine")
}

// Granting a new version replaces the old in one step: the old version stops
// matching the moment the new one is made.
func TestGrantSupersedesTheOldVersionAtomically(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("ada", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	ctx, a := f.person("ada"), f.access("ada")
	v1, err := f.grantNow(ctx, a, conn.ID, account(d.ID))
	require.NoError(t, err)
	f.editDraft(d.ID, workflowYAML("crm-sync", conn.ID)+"# v2\n")
	v2, err := f.grantNow(ctx, a, conn.ID, account(d.ID))
	require.NoError(t, err)
	require.NotEqual(t, v1.Principal.Digest, v2.Principal.Digest)

	_, err = f.matchGrant(conn.ID, v1.Principal)
	require.ErrorIs(t, err, core.ErrGrantNotFound, "the old version is unusable after the new one is granted")
	got, err := f.matchGrant(conn.ID, v2.Principal)
	require.NoError(t, err)
	assert.Equal(t, v2.ID, got.ID)
	all, err := f.svc.ListGrantsForTest(context.Background(), conn.ID)
	require.NoError(t, err)
	live := 0
	for _, g := range all {
		if g.Live() {
			live++
		}
	}
	assert.Equal(t, 1, live, "one live grant per principal")
}

func svcerrMessage(err error) string { return svcerr.ToConnect(err).Message() }

// A grant needs the digest the administrator reviewed: none is refused with
// connection_grant_review_required and nothing is granted.
func TestGrantWorkflowRequiresAReviewedDigest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	_, err := f.svc.GrantWorkflow(f.person("ada"), f.access("ada"), conn.ID, connectiongrants.Grant{Principal: account(d.ID)})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonReviewRequired, reasonOf(err))
	all, err := f.svc.ListGrantsForTest(context.Background(), conn.ID)
	require.NoError(t, err)
	assert.Empty(t, all)
}
