// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// The provider-account clause of moving a project to another org
// (control-plane docs/design/org-provider-accounts.md §6, "Project moved", and
// the P8 row of §14): the moved chats' threads drop every sticky account
// another org funds, so the target's scope chooses afresh; the person's own
// accounts are kept; and the triggers' unattended funding is re-stamped for
// the target inside the move (P11 fills the seam in).

const (
	mvOwner = "user-mv-owner"
	mvSrc   = "org-mv-src"
	mvDst   = "org-mv-dst"
)

// commit is the move's transaction without the owner's refetch, which the db
// package's own tests cover.
func (f *credFixture) commit(ctx context.Context, c core.ProjectOrgMoveCommit) (*core.ProjectOrgMoveResult, error) {
	return store.CommitProjectOrgMove(ctx, f.env.ORM, c, nil)
}

func (f *credFixture) mvProject(id string) {
	f.t.Helper()
	now := credT0
	org := mvSrc
	require.NoError(f.t, store.InsertProject(context.Background(), f.env.Repo.ORM(), &db.Project{
		ID: id, Name: id, Path: "/tmp/" + id, UserID: mvOwner, OrgID: &org,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
}

// mvChat creates an idle chat of the project in the source org, with its
// root thread (the chat's id).
func (f *credFixture) mvChat(id, projectID string) {
	f.t.Helper()
	ctx := context.Background()
	now := credT0
	org := mvSrc
	require.NoError(f.t, rowreads.Of(f.env.Repo).CreateChat(ctx, &db.Chat{
		ID: id, Title: id, ProjectID: projectID, UserID: mvOwner, OrgID: &org,
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := store.InsertThread(ctx, f.env.ORM, &db.Thread{ID: id, ChatID: id, CreatedAt: now})
	require.NoError(f.t, err)
}

func (f *credFixture) mvTrigger(id, projectID string) {
	f.t.Helper()
	config, err := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * 1-5"}, Timezone: "UTC", Overlap: core.ScheduleOverlapSkip})
	require.NoError(f.t, err)
	now := credT0
	org := mvSrc
	require.NoError(f.t, triggertest.Create(context.Background(), f.env.Repo, &core.Trigger{
		ID: id, UserID: mvOwner, ProjectID: projectID, Name: id, Kind: core.TriggerKindSchedule,
		Enabled: true, Workflow: "nightly", Config: config, OrgID: &org, CreatedAt: now, UpdatedAt: now,
	}))
}

func (f *credFixture) assign(threadID, provider, accountID string) {
	f.t.Helper()
	f.exec(`INSERT INTO thread_provider_accounts (thread_id, provider, account_id, assigned_at, reason)
		VALUES ($1, $2, $3, $4, 'initial')`, threadID, provider, accountID, credT0)
}

func (f *credFixture) assigned(threadID string) map[string]string {
	f.t.Helper()
	rows, err := f.env.SQL.QueryContext(context.Background(),
		`SELECT provider, account_id FROM thread_provider_accounts WHERE thread_id = $1`, threadID)
	require.NoError(f.t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var p, a string
		require.NoError(f.t, rows.Scan(&p, &a))
		out[p] = a
	}
	require.NoError(f.t, rows.Err())
	return out
}

// mvPrepared records a move of projectID from the source to the target and
// advances it to prepared, as control-plane's Prepare step would.
func (f *credFixture) mvPrepared(projectID string) *core.ProjectOrgMove {
	f.t.Helper()
	ctx := context.Background()
	m, created, err := store.InsertProjectOrgMove(ctx, f.env.ORM, &core.ProjectOrgMove{
		ID: uuid.NewString(), ProjectID: projectID, OwnerUserID: mvOwner, ActorUserID: mvOwner,
		FromOrgID: mvSrc, ToOrgID: mvDst, RequestKey: uuid.NewString(),
	})
	require.NoError(f.t, err)
	require.True(f.t, created)
	m, err = store.TransitionProjectOrgMove(ctx, f.env.ORM, m.ID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", nil)
	require.NoError(f.t, err)
	return m
}

// A moved chat's next call resolves in the target's scope: the chat is the
// target's, and none of its threads is still pinned to an account the source
// org funds (its own key, a member's seat or managed key attributed to it).
// The person's own accounts, and a target-org account, stay assigned; the
// owner's chat in a project that did not move keeps its assignment.
func TestMoveProjectOrgClearsAssignmentsAnotherOrgFunds(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	f.mvProject("p-move")
	f.mvChat("c-move", "p-move")
	f.mvChat("c-move-sub", "p-move")
	f.mvProject("p-stay")
	f.mvChat("c-stay", "p-stay")

	f.orgKey("k-src", mvSrc)
	f.orgKey("k-dst", mvDst)
	f.personal("seat-src", mvOwner, mvSrc, "workspace")
	f.personal("managed-src", mvOwner, mvSrc, "managed")
	f.personal("mine", mvOwner, "", "")
	f.assign("c-move", "anthropic", "k-src")
	f.assign("c-move", "claude", "seat-src")
	f.assign("c-move", "reliant", "managed-src")
	f.assign("c-move", "openrouter", "k-dst")
	f.assign("c-move", "openai", "mine")
	f.assign("c-move-sub", "anthropic", "k-src")
	f.assign("c-stay", "anthropic", "k-src")

	move := f.mvPrepared("p-move")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"openrouter": "k-dst", "openai": "mine"}, f.assigned("c-move"),
		"only the person's own account and the target's are kept")
	assert.Empty(t, f.assigned("c-move-sub"), "every thread of every moved chat is cleared")
	assert.Equal(t, map[string]string{"anthropic": "k-src"}, f.assigned("c-stay"), "a chat that did not move keeps its account")

	chat, err := store.GetChat(ctx, f.env.Repo.ORM(), "c-move")
	require.NoError(t, err)
	require.NotNil(t, chat.OrgID)
	assert.Equal(t, mvDst, *chat.OrgID, "the next call is scoped to the target org (chatScope reads the row)")
	assert.Equal(t, 5, f.count(`SELECT count(*) FROM provider_accounts`), "accounts themselves never move or go")
}

// The move calls the trigger-funding seam once, inside its transaction, after
// every trigger of the project is the target's and paused; an error from it
// rolls the whole move back. P11 replaces the seam's body with the re-stamp
// of triggers.unattended_funding.
func TestMoveProjectOrgCallsTheTriggerFundingSeam(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	f.mvProject("p-move")
	f.mvChat("c-move", "p-move")
	f.mvTrigger("t-1", "p-move")
	f.mvTrigger("t-2", "p-move")
	f.mvProject("p-stay")
	f.mvTrigger("t-stay", "p-stay")

	type call struct {
		inTx            bool
		moveID, to      string
		commit          string
		moved, enabled  int
		otherProjectSrc int
	}
	var calls []call
	fail := errors.New("seam refused")
	var refuse bool
	store.SetRestampMovedTriggerFunding(t, func(ctx context.Context, odb orm.Context, c core.ProjectOrgMoveCommit, move *core.ProjectOrgMove) error {
		got := call{inTx: orm.InTx(ctx), moveID: move.ID, to: move.ToOrgID, commit: c.MoveID}
		var counts []struct {
			Moved   int `bun:"moved"`
			Enabled int `bun:"enabled"`
			Other   int `bun:"other"`
		}
		if err := odb.Bun().NewRaw(`SELECT
			(SELECT count(*) FROM triggers WHERE project_id = ?0 AND org_id = ?1) AS moved,
			(SELECT count(*) FROM triggers WHERE project_id = ?0 AND enabled) AS enabled,
			(SELECT count(*) FROM triggers WHERE project_id = 'p-stay' AND org_id = ?2) AS other`,
			move.ProjectID, move.ToOrgID, mvSrc).Scan(ctx, &counts); err != nil {
			return err
		}
		got.moved, got.enabled, got.otherProjectSrc = counts[0].Moved, counts[0].Enabled, counts[0].Other
		calls = append(calls, got)
		if refuse {
			return fail
		}
		return nil
	})

	// Refused: nothing of the move is written.
	refuse = true
	move := f.mvPrepared("p-move")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.ErrorIs(t, err, fail)
	assert.Equal(t, 0, f.count(`SELECT count(*) FROM projects WHERE id = 'p-move' AND org_id = $1`, mvDst))
	assert.Equal(t, 2, f.count(`SELECT count(*) FROM triggers WHERE project_id = 'p-move' AND enabled AND org_id = $1`, mvSrc))
	got, err := store.GetProjectOrgMove(ctx, f.env.ORM, move.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ProjectOrgMoveStatePrepared, got.State, "the move may be retried")

	// Accepted: the move commits.
	refuse = false
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	want := call{inTx: true, moveID: move.ID, to: mvDst, commit: move.ID, moved: 2, enabled: 0, otherProjectSrc: 1}
	assert.Equal(t, []call{want, want}, calls,
		"called inside the transaction, with every trigger of the project already the target's and paused")

	// A retried commit of a committed move writes nothing and does not stamp again.
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Len(t, calls, 2)
}

// A moved chat's personal-funding question or lease, and its threads' funding
// provenance, were about the source org's accounts: the move clears them in its
// transaction, so in the target org the chat asks afresh (review of #2694,
// round 3, B2). A chat that did not move keeps both.
func TestMoveProjectOrgClearsPersonalFunding(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	f.mvProject("p-move")
	f.mvChat("c-move", "p-move")
	f.mvProject("p-stay")
	f.mvChat("c-stay", "p-stay")
	until := credT0.Add(time.Hour)
	for _, chat := range []string{"c-move", "c-stay"} {
		require.NoError(t, store.PutChatPersonalFunding(ctx, f.env.ORM, core.PersonalFunding{
			ChatID: chat, UserID: mvOwner, OrgID: mvSrc, State: core.PersonalFundingUsePersonal,
			Reason: core.PersonalFundingLimited, LeaseUntil: &until, AskedAt: credT0, UpdatedAt: credT0,
		}))
		require.NoError(t, store.PutThreadFunding(ctx, f.env.ORM, chat, mvSrc, "org_key", "k-src", credT0))
	}

	move := f.mvPrepared("p-move")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	assert.Equal(t, 0, f.count(`SELECT count(*) FROM chat_personal_funding WHERE chat_id = 'c-move'`), "the lease does not follow the chat")
	assert.Equal(t, 0, f.count(`SELECT count(*) FROM thread_funding WHERE thread_id = 'c-move'`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM chat_personal_funding WHERE chat_id = 'c-stay'`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM thread_funding WHERE thread_id = 'c-stay'`))
}

// A project's groups are its org's: the move takes it out of them.
func TestMoveProjectOrgTakesTheProjectOutOfItsGroups(t *testing.T) {
	f := newCredFixture(t)
	f.mvProject("p-move")
	f.mvProject("p-stay")
	f.exec(`INSERT INTO project_groups (id, org_id, created_by, name) VALUES ('g-1', $1, $2, 'Shop')`, mvSrc, mvOwner)
	f.exec(`INSERT INTO project_group_members (group_id, project_id, position) VALUES ('g-1', 'p-move', 0), ('g-1', 'p-stay', 1)`)

	move := f.mvPrepared("p-move")
	_, err := f.commit(context.Background(), core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	assert.Equal(t, 0, f.count(`SELECT count(*) FROM project_group_members WHERE project_id = 'p-move'`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM project_group_members WHERE project_id = 'p-stay'`))
}

// thread_funding records who pays for a thread's calls: a write on the same
// account is a no-op, a change replaces it, and the row outlives the account's
// deletion (no foreign key to provider_accounts), going only with its thread.
func TestThreadFundingPersistsAcrossAccountDeletion(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	f.mvProject("p-1")
	f.mvChat("c-1", "p-1")
	f.orgKey("k-src", mvSrc)

	require.NoError(t, store.PutThreadFunding(ctx, f.env.ORM, "c-1", mvSrc, "org_key", "k-src", credT0))
	require.NoError(t, store.PutThreadFunding(ctx, f.env.ORM, "c-1", mvSrc, "org_key", "k-src", credT0.Add(time.Hour)))
	funding, org, acct, found, err := store.GetThreadFunding(ctx, f.env.ORM, "c-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []string{"org_key", mvSrc, "k-src"}, []string{funding, org, acct})
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM thread_funding WHERE thread_id = 'c-1' AND updated_at = $1`, credT0),
		"the same account again writes nothing")

	f.exec(`DELETE FROM provider_accounts WHERE id = 'k-src'`)
	funding, _, acct, found, err = store.GetThreadFunding(ctx, f.env.ORM, "c-1")
	require.NoError(t, err)
	require.True(t, found, "provenance outlives the account")
	assert.Equal(t, "org_key", funding)
	assert.Equal(t, "k-src", acct)

	require.NoError(t, store.PutThreadFunding(ctx, f.env.ORM, "c-1", mvSrc, "personal", "mine", credT0.Add(2*time.Hour)))
	funding, _, acct, _, err = store.GetThreadFunding(ctx, f.env.ORM, "c-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"personal", "mine"}, []string{funding, acct}, "a new account replaces it")

	_, _, _, found, err = store.GetThreadFunding(ctx, f.env.ORM, "no-such-thread")
	require.NoError(t, err)
	assert.False(t, found)
	require.NoError(t, rowreads.Of(f.env.Repo).DeleteChat(ctx, "c-1"))
	assert.Equal(t, 0, f.count(`SELECT count(*) FROM thread_funding`), "it goes with its thread")
}

// The source org's alerts may still be sent with a webhook's old tokens, so the
// move ends the previous one (WebhookPreviousTokenGrace), and the renewal after
// it keeps none, pending already or not, also once the trigger is on again.
func TestMoveProjectOrgEndsThePreviousWebhookToken(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	stage := func(id string) {
		t.Helper()
		_, err := store.StageTriggerWebhookPendingToken(ctx, f.env.ORM, id, []byte("new"), []byte("sealed"), true)
		require.NoError(t, err)
	}
	const pending, idle, stay = "t-pending", "t-idle", "t-stay"
	f.mvProject("p-move")
	f.mvProject("p-stay")
	f.mvTrigger(pending, "p-move")
	f.mvTrigger(idle, "p-move")
	f.mvTrigger(stay, "p-stay")
	f.exec(`UPDATE triggers SET webhook_token_hash = 'old'`)
	f.exec(`UPDATE triggers SET webhook_token_hash = 'current', webhook_token_previous_hash = 'old', webhook_token_previous_until = now() + interval '1 minute'`)
	stage(pending)
	stage(stay)

	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: f.mvPrepared("p-move").ID})
	require.NoError(t, err)
	previous := func(id string) string {
		t.Helper()
		creds, err := store.GetTriggerWebhookCredentials(ctx, f.env.ORM, id)
		require.NoError(t, err)
		assert.Equal(t, len(creds.PreviousTokenHash) > 0, creds.PreviousTokenUntil != nil)
		return string(creds.PreviousTokenHash)
	}
	assert.Empty(t, previous(pending))
	assert.Empty(t, previous(idle))
	assert.Equal(t, "old", previous(stay), "a trigger that did not move keeps it")

	for _, id := range []string{pending, idle} {
		moved, err := store.GetTrigger(ctx, f.env.ORM, id)
		require.NoError(t, err)
		resumed, err := store.ResumePausedTrigger(ctx, f.env.ORM, id, core.TriggerPausedOrgMove, moved.UpdatedAt)
		require.NoError(t, err)
		require.True(t, resumed)
	}
	stage(pending)
	stage(idle)
	for _, id := range []string{pending, idle, stay} {
		require.NoError(t, store.PromoteTriggerWebhookPendingToken(ctx, f.env.ORM, id, []byte("new")))
	}
	assert.Empty(t, previous(pending), "the renewal pending at the move keeps nothing")
	assert.Empty(t, previous(idle), "nor does the first one after it")
	assert.Equal(t, "current", previous(stay))

	// The move's word is settled: the next renewal keeps its predecessor again.
	stage(idle)
	require.NoError(t, store.PromoteTriggerWebhookPendingToken(ctx, f.env.ORM, idle, []byte("new")))
	assert.Equal(t, "new", previous(idle))
}

// The move re-stamps every moved trigger's unattended funding for the target
// org, as if created there (org-provider-accounts §11.3): org_only when it
// has two or more live members, any for a solo org and when the count is
// unknown. A trigger that did not move keeps its stamp.
func TestMoveProjectOrgRestampsTheMovedTriggers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		commit func(id string) core.ProjectOrgMoveCommit
		want   string
	}{
		{"a team org", func(id string) core.ProjectOrgMoveCommit {
			return core.ProjectOrgMoveCommit{MoveID: id, TargetLiveMembers: 2, TargetLiveMembersKnown: true}
		}, "org_only"},
		{"a solo org", func(id string) core.ProjectOrgMoveCommit {
			return core.ProjectOrgMoveCommit{MoveID: id, TargetLiveMembers: 1, TargetLiveMembersKnown: true}
		}, "any"},
		{"an unknown count", func(id string) core.ProjectOrgMoveCommit { return core.ProjectOrgMoveCommit{MoveID: id} }, "any"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCredFixture(t)
			ctx := context.Background()
			f.mvProject("p-move")
			f.mvTrigger("t-1", "p-move")
			f.mvProject("p-stay")
			f.mvTrigger("t-stay", "p-stay")
			_, err := f.env.ORM.Bun().NewRaw(`UPDATE triggers SET unattended_funding = 'org_only' WHERE id = 't-stay'`).Exec(ctx)
			require.NoError(t, err)
			move := f.mvPrepared("p-move")
			_, err = f.commit(ctx, tc.commit(move.ID))
			require.NoError(t, err)
			assert.Equal(t, 1, f.count(`SELECT count(*) FROM triggers WHERE id = 't-1' AND unattended_funding = $1`, tc.want))
			assert.Equal(t, 1, f.count(`SELECT count(*) FROM triggers WHERE id = 't-stay' AND unattended_funding = 'org_only'`),
				"a trigger that did not move keeps its stamp")
		})
	}
}

// A move to another org unshares a following chat once, in the org that loses
// it, and shares nothing in the target.
func TestMoveProjectOrgReportsAFollowingChatUnshared(t *testing.T) {
	f := newCredFixture(t)
	ctx := context.Background()
	f.mvProject("p-move")
	f.mvChat("c-follow", "p-move")
	f.exec(`UPDATE chats SET visibility = 'project' WHERE id = 'c-follow'`)
	f.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = 'p-move'`)

	move := f.mvPrepared("p-move")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	feed := func(org string) []reliantv1.OrgUpdateType {
		rows, err := store.OrgUpdatesSince(ctx, f.env.ORM, org, 0, 100)
		require.NoError(t, err)
		out := []reliantv1.OrgUpdateType{}
		for _, r := range rows {
			if r.ResourceID == "c-follow" {
				out = append(out, reliantv1.OrgUpdateType(r.UpdateType))
			}
		}
		return out
	}
	assert.Equal(t, []reliantv1.OrgUpdateType{
		reliantv1.OrgUpdateType_ORG_UPDATE_TYPE_SHARED, reliantv1.OrgUpdateType_ORG_UPDATE_TYPE_UNSHARED,
	}, feed(mvSrc))
	assert.Empty(t, feed(mvDst))
}
