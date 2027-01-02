// Copyright (c) 2026 Reliant Labs

package connections_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// deniedOf is connID's "denied" rows, once the background has written them.
func (e *env) deniedOf(connID string) []core.ConnectionEvent {
	e.t.Helper()
	connections.WaitForRefusals(e.resolver)
	var out []core.ConnectionEvent
	for _, ev := range e.eventsOf(connID) {
		if ev.Kind == core.ConnectionEventDenied {
			out = append(out, ev)
		}
	}
	return out
}

// subAgentThread adds a thread of its own to run's chat, under the chat's
// workflow or, as an inline workflow node's, under none.
func (e *env) subAgentThread(chatID string, workflow bool) string {
	e.t.Helper()
	th := &db.Thread{ID: uuid.NewString(), ChatID: chatID, CreatedAt: fixedNow}
	if workflow {
		th.WorkflowID = &chatID
	}
	_, err := rowreads.Of(e.repo).CreateThread(context.Background(), th)
	require.NoError(e.t, err)
	return th.ID
}

// The chat is read from the run, however the run is named, and is the same on
// each row one use writes.
func TestAudit_AnOrganizationsRowsNameTheChatOfTheRun(t *testing.T) {
	e, _ := newAuditEnv(t)
	ctx := authz.WithMembership(context.Background(), acme)
	conn := e.apiKeyConnection("ada", "org-1", core.ConnectionAccessGrants, "key-canary-chat")
	chat := e.newRunInOrg("dana", "org-1")

	for name, run := range map[string]string{
		"the chat's main run":                 chat,
		"a sub-agent's thread":                e.subAgentThread(chat, true),
		"a thread that names no workflow row": e.subAgentThread(chat, false),
	} {
		before := len(e.eventsOf(conn.ID))
		resolved, err := e.resolver.ForCall(ctx, serverCall(run), connections.Ref{ConnectionID: conn.ID})
		require.NoError(t, err, name)
		require.NoError(t, resolved.Apply(mustReq(t, "https://api.example.com/v1")), name)
		require.Error(t, resolved.Apply(mustReq(t, "https://elsewhere.example.com/v1")), name)
		rows := e.eventsOf(conn.ID)[before:]
		require.Equal(t, []string{core.ConnectionEventUsed, core.ConnectionEventSent, core.ConnectionEventDenied}, kindsOf(rows), name)
		for _, ev := range rows {
			require.Equal(t, chat, ev.ChatID, "%s: %s", name, ev.Kind)
			require.Equal(t, run, ev.RunID, name)
		}
	}

	_, err := e.resolver.ForMember(ctx, "dana", "org-1", connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	rows := e.eventsOf(conn.ID)
	require.Empty(t, rows[len(rows)-1].ChatID, "a person's own act has no chat")

	own := e.apiKeyConnection("dana", "", core.ConnectionAccessGrants, "key-canary-own")
	_, err = e.resolver.ForCall(ctx, serverCall(chat), connections.Ref{ConnectionID: own.ID})
	require.NoError(t, err)
	rows = e.eventsOf(own.ID)
	require.Empty(t, rows[len(rows)-1].ChatID, "a personal connection's row names no chat")
	require.Equal(t, chat, rows[len(rows)-1].RunID)
}

func TestRefusal_AGrantThatDoesNotAllowTheUseIsRecorded(t *testing.T) {
	e := newEnv(t)
	ctx := authz.WithMembership(context.Background(), acme)
	conn := e.apiKeyConnection("ada", "org-1", core.ConnectionAccessGrants, "key-canary-denied")
	chat := e.newRunInOrg("dana", "org-1")
	ref := connections.Ref{ConnectionID: conn.ID}

	// Questions before any use leave no row.
	_, err := e.resolver.Usable(ctx, serverCall(chat), []connections.Ref{ref})
	require.NoError(t, err)
	require.Error(t, e.resolver.UsableBy(ctx, "dana", "org-1", ref))
	require.Error(t, e.resolver.OrgConnectionUsable(ctx, "dana", "org-1", ref))
	require.Empty(t, e.deniedOf(conn.ID))

	_, err = e.resolver.ForCall(ctx, serverCall(chat), ref)
	require.Equal(t, core.ConnectionReasonNotGranted, reasonOf(err))
	rows := e.deniedOf(conn.ID)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, core.ConnectionReasonNotGranted, got.Reason)
	require.Equal(t, core.ConnectionOutcomeDenied, got.Outcome)
	require.Equal(t, []string{"dana", chat, chat, "n1", "tc1", "worker"}, []string{got.UserID, got.ChatID, got.RunID, got.NodeID, got.ToolCallID, got.Actor})
}

// A member who names their organization's connection outside it leaves one row
// there, with nothing of where they were. The refusal reads the same as for an
// id that does not exist.
func TestRefusal_AMembersUseOutsideTheOrganizationIsRecorded(t *testing.T) {
	e := newEnv(t)
	roles := orgRoles{"org-1": {"ada": "admin", "dana": "member"}, "org-2": {"dana": "member", "erin": "member"}}
	ctx := authz.WithMembership(context.Background(), roles)
	conn := e.orgConnection("org-1", "ada", "Org GitHub", "org-key-0001")
	personal := e.apiKeyConnectionFor("github", "ada", "", core.ConnectionAccessOwner, "adas-own-key")

	use := func(ctx context.Context, user, org, id, trigger string) error {
		call := serverCall(e.newRunInOrg(user, org))
		call.TriggerID = trigger
		_, err := e.resolver.ForCall(ctx, call, connections.Ref{ConnectionID: id})
		require.Error(t, err)
		return err
	}
	missing := use(ctx, "dana", "org-2", "conn-none", "")
	require.Equal(t, missing.Error(), use(ctx, "dana", "org-2", conn.ID, "").Error(), "the caller learns nothing")
	rows := e.deniedOf(conn.ID)
	require.Len(t, rows, 1)
	require.Equal(t, core.ConnectionEvent{
		ID: rows[0].ID, At: rows[0].At, ConnectionID: conn.ID, UserID: "dana", Kind: core.ConnectionEventDenied,
		Actor: "worker", Outcome: core.ConnectionOutcomeDenied, Reason: core.ConnectionReasonOutsideOrg,
	}, rows[0], "no run, chat, node or call of another organization")

	_ = use(ctx, "dana", "org-2", conn.ID, "trg-of-org-2")
	rows = e.deniedOf(conn.ID)
	require.Len(t, rows, 2)
	require.Equal(t, "trigger", rows[1].Actor, "nor its trigger")

	_ = use(ctx, "erin", "org-2", conn.ID, "")
	_ = use(authz.WithMembership(context.Background(), membershipOutage{}), "dana", "org-2", conn.ID, "")
	_ = use(authz.WithCredentialOrg(ctx, "org-2"), "dana", "org-2", conn.ID, "")
	require.Len(t, e.deniedOf(conn.ID), 2, "no row for a stranger, for a membership nobody could check, or for a credential of another organization")
	_ = use(ctx, "dana", "org-2", personal.ID, "")
	require.Empty(t, e.deniedOf(personal.ID), "someone else's own connection shows its owner no stranger")
}

func TestRefusal_RecordingIsLimitedPerPersonAndNeverChangesTheAnswer(t *testing.T) {
	e, st := newAuditEnv(t)
	e.resolver = connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: st, Tokens: e.tokens,
	})
	connections.SetRefusalClock(e.resolver, func() time.Time { return fixedNow })
	ctx := authz.WithMembership(context.Background(), acme)
	conn := e.apiKeyConnection("ada", "org-1", core.ConnectionAccessGrants, "key-canary-limit")
	refuse := func(user string) {
		t.Helper()
		_, err := e.resolver.ForMember(ctx, user, "org-1", connections.Ref{ConnectionID: conn.ID})
		require.Equal(t, core.ConnectionReasonNotGranted, reasonOf(err))
		connections.WaitForRefusals(e.resolver)
	}

	st.failInserts.Store(true)
	refuse("dana")
	require.Empty(t, e.deniedOf(conn.ID), "a write that fails changes only the history")
	st.failInserts.Store(false)
	for range 30 {
		refuse("dana")
	}
	require.Len(t, e.deniedOf(conn.ID), 19, "twenty a minute, the failed one included")
	refuse("olivia")
	require.Len(t, e.deniedOf(conn.ID), 20, "another person's are still recorded")
}

// A database that hangs holds neither the refusal nor more than a bounded
// number of writes.
func TestRefusal_ASlowDatabaseHoldsNothingUp(t *testing.T) {
	e, st := newAuditEnv(t)
	slow := &hangingStore{auditedStore: st, release: make(chan struct{}), entered: make(chan struct{}, 1000)}
	e.resolver = connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: slow, Tokens: e.tokens,
	})
	users := map[string]string{}
	for range 40 {
		users["user-"+uuid.NewString()] = "member"
	}
	ctx := authz.WithMembership(context.Background(), orgRoles{"org-1": users})
	conn := e.apiKeyConnection("ada", "org-1", core.ConnectionAccessGrants, "key-canary-slow")
	for user := range users {
		_, err := e.resolver.ForMember(ctx, user, "org-1", connections.Ref{ConnectionID: conn.ID})
		require.Equal(t, core.ConnectionReasonNotGranted, reasonOf(err), "the answer does not wait for the row")
	}
	close(slow.release)
	connections.WaitForRefusals(e.resolver)
	require.Len(t, slow.entered, 16, "the writes under way are bounded; the others are dropped")
}

type hangingStore struct {
	*auditedStore
	release, entered chan struct{}
}

func (s *hangingStore) AppendConnectionEvent(context.Context, core.ConnectionEvent) error {
	s.entered <- struct{}{}
	<-s.release
	return nil
}

// giveToOrg makes a person's plain connection orgID's, its secrets sealed under
// the organization's tenant.
func (e *env) giveToOrg(connID, orgID string) {
	e.t.Helper()
	ctx := context.Background()
	conn, err := e.store.GetLiveConnection(ctx, connID)
	require.NoError(e.t, err)
	secrets, err := e.store.GetOwnedSecrets(ctx, conn.Owner(), connID)
	require.NoError(e.t, err)
	for field, sec := range secrets {
		aad := connections.SecretAAD(connID, field)
		plain, err := e.vault.Open(ctx, vault.UserTenant(conn.UserID), sec.Ciphertext, aad)
		require.NoError(e.t, err)
		ct, err := e.vault.Seal(ctx, vault.OrgTenant(orgID), plain, aad)
		require.NoError(e.t, err)
		_, err = e.raw.Exec(`UPDATE connection_secrets SET ciphertext = $1 WHERE connection_id = $2 AND field = $3`, ct, connID, field)
		require.NoError(e.t, err)
	}
	_, err = e.raw.Exec(`UPDATE connections SET owner_kind = 'org', org_id = $2 WHERE id = $1`, connID, orgID)
	require.NoError(e.t, err)
}

// An organization's connection outlives the admin who connected it, so the
// renewal of its token is nobody's act.
func TestRefresh_AnOrganizationsRenewalNamesNobody(t *testing.T) {
	e := newEnv(t)
	own := e.connect("alice", "mine")
	org := e.connect("ada", "to the org")
	e.giveToOrg(org.ID, "org-1")
	for _, c := range []struct {
		conn, user string
		owner      core.ConnectionOwner
	}{{own.ID, "alice", core.UserConnectionOwner("alice")}, {org.ID, "", core.OrgConnectionOwner("org-1")}} {
		e.expireAccessToken(c.conn)
		_, err := connections.OwnedToken(context.Background(), e.tokens, c.owner, c.conn)
		require.NoError(t, err)
		require.Equal(t, 1, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = 'refreshed' AND actor = 'worker' AND user_id = $2`, c.conn, c.user))
	}
}

// The history of an organization's deleted connection stays readable to its
// owners and admins, as people. To anyone else it is not found, and so is a
// deleted personal connection to its owner.
func TestQueryEvents_ADeletedConnectionOfTheOrganization(t *testing.T) {
	e := newEnv(t)
	e.svc.WithOrgConnections(true)
	conn := e.orgConnection("org-1", "ada", "Org GitHub", "org-key-0002")
	f := core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: 100}
	require.NoError(t, e.svc.DeleteOrg(asIn(acme), "ada", "org-1", conn.ID))

	for _, admin := range []string{"ada", "olivia"} {
		evs, err := e.svc.QueryEvents(asIn(acme), admin, "org-1", f)
		require.NoError(t, err, admin)
		require.Equal(t, []string{core.ConnectionEventDeleted, core.ConnectionEventCreated}, kindsOf(evs), admin)
	}
	_, err := e.svc.QueryEvents(asIn(acme), "dana", "org-1", f)
	require.ErrorIs(t, err, connections.ErrNotFound, "a member")
	software := authz.WithCredentialKind(authz.WithMembership(context.Background(), acme), authz.CredentialKindSoftware)
	_, err = e.svc.QueryEvents(software, "ada", "org-1", f)
	require.ErrorIs(t, err, connections.ErrNotFound, "an admin's agent credential")
	_, err = e.svc.QueryEvents(asIn(acme), "mallory", "org-1", f)
	require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err))
	other := orgRoles{"org-2": {"zoe": "admin"}}
	_, err = e.svc.QueryEvents(asIn(other), "zoe", "org-2", f)
	require.ErrorIs(t, err, connections.ErrNotFound, "another organization's admin")
	_, err = e.svc.QueryEvents(asIn(acme), "ada", "org-1", core.ConnectionEventFilter{ConnectionID: "conn-none"})
	require.ErrorIs(t, err, connections.ErrNotFound, "an id that never existed")

	own := e.connect("alice", "mine")
	require.NoError(t, e.svc.Delete(context.Background(), "alice", own.ID))
	_, err = e.svc.QueryEvents(asIn(acme), "alice", "", core.ConnectionEventFilter{ConnectionID: own.ID})
	require.ErrorIs(t, err, connections.ErrNotFound)
}
