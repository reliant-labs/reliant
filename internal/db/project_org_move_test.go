// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// Moving a project to another org (control-plane
// docs/design/org-project-move.md §1.2, §2, §3.2): the rows that move are
// restamped, the rows that stay are untouched, and the move refuses running
// work and serializes with every org-sensitive write of the owner.

const (
	moveOwner = "user-move-owner"
	moveSrc   = "org-src"
	moveDst   = "org-dst"
)

type moveFixture struct {
	t    *testing.T
	repo *TestDB
	raw  *sql.DB
}

func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	repo, raw, cleanup := setupTestRepo(t)
	t.Cleanup(cleanup)
	return &moveFixture{t: t, repo: repo, raw: raw}
}

// commit is what orgmove's commit step runs: the move's transaction, with the
// refetch the owner's clients get in it.
func (f *moveFixture) commit(ctx context.Context, c core.ProjectOrgMoveCommit) (*core.ProjectOrgMoveResult, error) {
	return store.CommitProjectOrgMove(ctx, f.repo.ORM(), c, func(ctx context.Context, res *core.ProjectOrgMoveResult) error {
		projectID := res.Move.ProjectID
		return chatupdates.Over(f.repo).EmitUserRefetch(ctx, res.Move.OwnerUserID, RefetchProjectOrgMoved, RefetchOpts{ProjectID: &projectID})
	})
}

func (f *moveFixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.raw.Exec(query, args...)
	require.NoError(f.t, err, query)
}

// project creates a project of the owner in org (nil: none yet).
func (f *moveFixture) project(id string, org *string) {
	f.t.Helper()
	now := time.Now().UTC()
	require.NoError(f.t, store.InsertProject(context.Background(), f.repo.ORM(), &Project{
		ID: id, Name: id, Path: "/tmp/" + id, UserID: moveOwner, OrgID: org,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
}

// chat creates an idle chat of the project, with its root thread, in org.
func (f *moveFixture) chat(id, projectID string, org *string) {
	f.t.Helper()
	now := time.Now().UTC()
	require.NoError(f.t, store.InsertChat(context.Background(), f.repo.ORM(), &Chat{
		ID: id, Title: id, ProjectID: projectID, UserID: moveOwner, OrgID: org,
		State: ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	createTestRootThread(f.t, f.repo, id)
}

// run inserts a run of the chat; it takes the chat's org on insert.
func (f *moveFixture) run(id, chatID string, status WorkflowStatus) {
	f.t.Helper()
	insertTestWorkflow(f.t, f.repo, id, chatID, "builtin://agent", status)
}

func (f *moveFixture) share(kind core.ShareKind, id string) {
	f.t.Helper()
	changed, err := applyShareChange(context.Background(), f.repo, core.ShareChange{
		Kind: kind, ResourceID: id, OrgID: moveSrc, OwnerUserID: moveOwner, ActorUserID: moveOwner, Action: core.ShareActionShare,
	})
	require.NoError(f.t, err)
	require.True(f.t, changed)
}

func (f *moveFixture) trigger(id, projectID string, enabled bool, connectionID *string) {
	f.t.Helper()
	tr := newTestTrigger(id, moveOwner, projectID, id)
	tr.Enabled = enabled
	tr.ConnectionID = connectionID
	tr.OrgID = strp(moveSrc)
	require.NoError(f.t, triggertest.Create(context.Background(), f.repo, tr))
}

// prepared records a move of projectID from src to dst and advances it to
// prepared, as control-plane's Prepare step would.
func (f *moveFixture) prepared(projectID string) *core.ProjectOrgMove {
	f.t.Helper()
	ctx := context.Background()
	m, created, err := store.InsertProjectOrgMove(ctx, f.repo.ORM(), &core.ProjectOrgMove{
		ID: uuid.NewString(), ProjectID: projectID, OwnerUserID: moveOwner, ActorUserID: moveOwner,
		FromOrgID: moveSrc, ToOrgID: moveDst, RequestKey: uuid.NewString(),
	})
	require.NoError(f.t, err)
	require.True(f.t, created)
	m, err = store.TransitionProjectOrgMove(ctx, f.repo.ORM(), m.ID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", nil)
	require.NoError(f.t, err)
	return m
}

func (f *moveFixture) org(table, id string) *string {
	f.t.Helper()
	var org sql.NullString
	require.NoError(f.t, f.raw.QueryRow(`SELECT org_id FROM `+table+` WHERE id = $1`, id).Scan(&org))
	if !org.Valid {
		return nil
	}
	return &org.String
}

func (f *moveFixture) visibility(table, id string) *string {
	f.t.Helper()
	var v sql.NullString
	require.NoError(f.t, f.raw.QueryRow(`SELECT visibility FROM `+table+` WHERE id = $1`, id).Scan(&v))
	if !v.Valid {
		return nil
	}
	return &v.String
}

func (f *moveFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.raw.QueryRow(query, args...).Scan(&n))
	return n
}

func strp(s string) *string { return &s }

// Every row §1.2 marks "moves" is restamped with the target org, shares are
// cleared with a share_events row each, triggers are paused and their org
// bindings cleared; every row it marks "stays", and every row of the owner's
// other project, is untouched.
func TestMoveProjectOrg_RestampsWhatMovesAndLeavesWhatStays(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src := strp(moveSrc)

	// The project, shared, with three chats: one shared and idle with a
	// finished run, one archived with a failed run and a finished sub-run,
	// one that stopped on an error.
	f.project("p-move", src)
	f.chat("c-shared", "p-move", src)
	f.chat("c-archived", "p-move", src)
	f.chat("c-error", "p-move", src)
	f.exec(`UPDATE chats SET state = $1 WHERE id = 'c-archived'`, ChatStateArchived)
	f.run("r-shared", "c-shared", core.Completed())
	f.run("r-archived", "c-archived", core.Failed())
	f.run("r-archived-sub", "c-archived", core.Completed())
	f.run("r-error", "c-error", core.Failed())
	f.share(core.ShareKindProject, "p-move")
	f.share(core.ShareKindChat, "c-shared")
	// A person named on the project (project_members).
	f.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p-move', 'erin', $1)`, moveOwner)
	// A person granted reply on one of its private chats (chat_members).
	f.exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ('c-archived', 'dana', 'reply', $1)`, moveOwner)

	// The owner's other project in the same org, with a shared chat, a run
	// and an enabled trigger: none of it moves.
	f.project("p-stay", src)
	f.chat("c-stay", "p-stay", src)
	f.run("r-stay", "c-stay", core.Completed())
	f.share(core.ShareKindChat, "c-stay")
	f.exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ('c-stay', 'dana', 'view', $1)`, moveOwner)
	f.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p-stay', 'erin', $1)`, moveOwner)
	f.trigger("t-stay", "p-stay", true, nil)

	// Triggers: enabled on the source org's bot, enabled on the owner's own
	// connection, paused by a person, paused by the system.
	f.exec(`INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', $1, $2, 'slack', 'api_key', 'Source bot', 'active'),
		       ('conn-mine', 'user', $1, NULL, 'slack', 'api_key', 'Mine', 'active')`, moveOwner, moveSrc)
	f.trigger("t-org-bound", "p-move", true, strp("conn-org"))
	f.trigger("t-personal", "p-move", true, strp("conn-mine"))
	f.trigger("t-person-paused", "p-move", false, nil)
	f.trigger("t-system-paused", "p-move", true, nil)
	paused, err := store.NewTriggerWritesExtStore(f.repo.ORM()).SystemPauseTrigger(ctx, "t-system-paused", core.TriggerPausedCreatorLeftOrg)
	require.NoError(t, err)
	require.True(t, paused)

	// Rows that stay: the owner's saved workflow, a user update about the
	// project (a log stamped with the org it was written in), a plan.
	draft := newDraftForTest(moveOwner)
	require.NoError(t, testDrafts(t, f.repo).CreateWorkflowDraft(ctx, draft))
	f.exec(`UPDATE workflow_drafts SET org_id = $1 WHERE id = $2`, moveSrc, draft.ID)
	require.NoError(t, chatupdates.Over(f.repo).CreateUserUpdate(ctx, &UserUpdate{
		UserID: moveOwner, ProjectID: strp("p-move"), UpdateType: UserUpdateProjectSettingsChanged,
		EntityType: EntityTypeProject, EntityID: "p-move", Data: []byte(`{}`),
	}))
	updatesBefore := f.count(`SELECT count(*) FROM user_updates WHERE user_id = $1 AND org_id = $2`, moveOwner, moveSrc)
	require.Positive(t, updatesBefore)
	shareEventsBefore := f.count(`SELECT count(*) FROM share_events`)

	move := f.prepared("p-move")
	res, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	require.False(t, res.AlreadyMoved)
	require.Nil(t, res.Blockers)

	// Moves.
	assert.Equal(t, strp(moveDst), f.org("projects", "p-move"))
	for _, id := range []string{"c-shared", "c-archived", "c-error"} {
		assert.Equal(t, strp(moveDst), f.org("chats", id), "chat %s", id)
		assert.Nil(t, f.visibility("chats", id), "chat %s", id)
	}
	for _, id := range []string{"r-shared", "r-archived", "r-archived-sub", "r-error"} {
		assert.Equal(t, strp(moveDst), f.org("workflows", id), "run %s", id)
	}
	assert.Nil(t, f.visibility("projects", "p-move"))
	assert.Equal(t, ChatStateArchived, f.chatState("c-archived"), "archived stays archived")

	triggers := map[string]*core.Trigger{}
	for _, id := range []string{"t-org-bound", "t-personal", "t-person-paused", "t-system-paused"} {
		tr, err := store.GetTrigger(ctx, f.repo.ORM(), id)
		require.NoError(t, err)
		assert.Equal(t, strp(moveDst), tr.OrgID, "trigger %s", id)
		assert.False(t, tr.Enabled, "trigger %s", id)
		triggers[id] = tr
	}
	assert.Equal(t, core.TriggerPausedOrgMoveSetup, triggers["t-org-bound"].PausedReason, "it needs a new binding before it can run")
	assert.Nil(t, triggers["t-org-bound"].ConnectionID, "the source org's bot is not carried")
	assert.Equal(t, core.TriggerPausedOrgMove, triggers["t-personal"].PausedReason)
	assert.Equal(t, strp("conn-mine"), triggers["t-personal"].ConnectionID, "the owner's own connection stays")
	assert.Empty(t, triggers["t-person-paused"].PausedReason, "a person's pause is kept, not claimed by the move")
	assert.Equal(t, core.TriggerPausedCreatorLeftOrg, triggers["t-system-paused"].PausedReason)
	assert.Equal(t, 4, f.count(`SELECT count(*) FROM trigger_changes WHERE operation = $1 AND user_id = $2`, core.TriggerChangeOrgMoved, moveOwner))

	// The cleared shares, recorded in the org that lost them.
	events, err := store.ListShareEvents(ctx, f.repo.ORM(), core.ShareKindProject, "p-move")
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, core.ShareActionMoved, events[0].Action)
	assert.Equal(t, moveSrc, events[0].OrgID)
	// The named person's removal, naming whom.
	assert.Zero(t, f.count(`SELECT count(*) FROM project_members WHERE project_id = 'p-move'`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM project_members WHERE project_id = 'p-stay'`), "a name on a project that stays stays")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM share_events WHERE resource_kind = 'project' AND resource_id = 'p-move'
		AND target_user_id = 'erin' AND action = $1 AND org_id = $2`, string(core.ShareActionMoved), moveSrc))
	events, err = store.ListShareEvents(ctx, f.repo.ORM(), core.ShareKindChat, "c-shared")
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, core.ShareActionMoved, events[0].Action)
	assert.Equal(t, moveSrc, events[0].OrgID)
	assert.Equal(t, moveOwner, events[0].ActorUserID)
	// The cleared grant, recorded in the org it was granted in, naming whom
	// it was about.
	assert.Zero(t, f.count(`SELECT count(*) FROM chat_members WHERE chat_id = 'c-archived'`))
	events, err = store.ListShareEvents(ctx, f.repo.ORM(), core.ShareKindChat, "c-archived")
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, core.ShareActionMoved, events[0].Action)
	assert.Equal(t, moveSrc, events[0].OrgID)
	assert.Equal(t, "dana", events[0].TargetUserID)
	assert.Equal(t, shareEventsBefore+4, f.count(`SELECT count(*) FROM share_events`))
	// The org feed (org-sharing S4) reports each unshare in the source org,
	// so its members' shared lists drop the items, and says nothing to the
	// target's.
	assert.Equal(t, 2, f.count(`SELECT count(*) FROM org_updates WHERE org_id = $1 AND update_type = $2 AND resource_id IN ('p-move', 'c-shared')`,
		moveSrc, int32(reliantv1.OrgUpdateType_ORG_UPDATE_TYPE_UNSHARED)))
	assert.Zero(t, f.count(`SELECT count(*) FROM org_updates WHERE org_id = $1`, moveDst))

	// Stays.
	assert.Equal(t, src, f.org("projects", "p-stay"))
	assert.Equal(t, src, f.org("chats", "c-stay"))
	assert.Equal(t, strp(string(core.VisibilityOrg)), f.visibility("chats", "c-stay"))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM chat_members WHERE chat_id = 'c-stay'`), "a grant on a chat that stays stays")
	assert.Equal(t, src, f.org("workflows", "r-stay"))
	stay, err := store.GetTrigger(ctx, f.repo.ORM(), "t-stay")
	require.NoError(t, err)
	assert.Equal(t, src, stay.OrgID)
	assert.True(t, stay.Enabled)
	assert.Equal(t, src, f.org("workflow_drafts", draft.ID), "saved workflows belong to no project")
	assert.Equal(t, updatesBefore, f.count(`SELECT count(*) FROM user_updates WHERE user_id = $1 AND org_id = $2`, moveOwner, moveSrc),
		"the user update log keeps the org each entry was stamped with")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM connections WHERE id = 'conn-org' AND org_id = $1`, moveSrc), "the source org's connection is not touched")

	// The ledger.
	got, err := store.GetProjectOrgMove(ctx, f.repo.ORM(), move.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ProjectOrgMoveStateMoved, got.State)
	assert.Equal(t, core.ProjectOrgMoveCounts{
		Chats: 3, Runs: 4, Triggers: 4, TriggersPaused: 2, SharesCleared: 4, BindingsCleared: 1,
	}, got.Counts)

	// A retried commit is a no-op that reports the move it made.
	again, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.True(t, again.AlreadyMoved)
	assert.Equal(t, got.Counts, again.Move.Counts)
	assert.Equal(t, 4, f.count(`SELECT count(*) FROM trigger_changes WHERE operation = $1`, core.TriggerChangeOrgMoved))
}

func (f *moveFixture) chatState(id string) ChatState {
	f.t.Helper()
	var s ChatState
	require.NoError(f.t, f.raw.QueryRow(`SELECT state FROM chats WHERE id = $1`, id).Scan(&s))
	return s
}

// A project the backfill has not reached is in the owner's default org: it
// moves from there, its chats and runs with it, and no other source org
// matches it.
func TestMoveProjectOrg_ANullOrgProjectIsInTheDefaultOrg(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-null", nil)
	f.chat("c-null", "p-null", nil)
	f.run("r-null", "c-null", core.Completed())

	move := f.prepared("p-null")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID, DefaultOrgID: "org-elsewhere"})
	require.ErrorIs(t, err, ErrOrgChanged, "the default org is not the move's source")
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.ErrorIs(t, err, ErrOrgChanged, "no default org: an unassigned project is in no org")
	assert.Nil(t, f.org("projects", "p-null"))

	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID, DefaultOrgID: moveSrc})
	require.NoError(t, err)
	assert.Equal(t, strp(moveDst), f.org("projects", "p-null"))
	assert.Equal(t, strp(moveDst), f.org("chats", "c-null"))
	assert.Equal(t, strp(moveDst), f.org("workflows", "r-null"))
}

// Running work refuses the move, names what runs, and writes nothing.
func TestMoveProjectOrg_RefusesUnlessQuiescent(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *moveFixture)
		check func(t *testing.T, b *core.ProjectOrgMoveBlockers)
	}{{
		name:  "a running chat",
		setup: func(f *moveFixture) { f.run("r-live", "c-1", core.Active()) },
		check: func(t *testing.T, b *core.ProjectOrgMoveBlockers) {
			require.Equal(t, 1, b.ChatsTotal)
			assert.Equal(t, "c-1", b.Chats[0].ChatID)
			assert.Equal(t, int32(reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING), b.Chats[0].Activity)
			assert.Equal(t, 1, b.LiveRuns)
		},
	}, {
		name: "a pending approval",
		setup: func(f *moveFixture) {
			f.run("r-gated", "c-1", core.Active())
			insertTestApproval(f.t, f.repo, "a-1", "c-1", 1)
		},
		check: func(t *testing.T, b *core.ProjectOrgMoveBlockers) {
			require.Equal(t, 1, b.ChatsTotal)
			assert.Equal(t, int32(reliantv1.ChatActivity_CHAT_ACTIVITY_AWAITING_INPUT), b.Chats[0].Activity)
		},
	}, {
		name:  "a paused run",
		setup: func(f *moveFixture) { f.run("r-paused", "c-1", core.Paused()) },
		check: func(t *testing.T, b *core.ProjectOrgMoveBlockers) {
			require.Equal(t, 1, b.ChatsTotal)
			assert.Equal(t, int32(reliantv1.ChatActivity_CHAT_ACTIVITY_PAUSED), b.Chats[0].Activity)
		},
	}, {
		name:  "a pending sub-run under an idle chat",
		setup: func(f *moveFixture) { f.run("r-sub", "c-1", core.Pending()) },
		check: func(t *testing.T, b *core.ProjectOrgMoveBlockers) {
			assert.Equal(t, 1, b.LiveRuns)
		},
	}, {
		name: "a running background process",
		setup: func(f *moveFixture) {
			now := time.Now()
			require.NoError(f.t, store.InsertBackgroundProcess(context.Background(), f.repo.ORM(), &BackgroundProcess{
				ID: uuid.New().String(), CreatedAt: now, UpdatedAt: now, StartedAt: now,
				Command: "npm run dev", WorkingDir: "/tmp", ProjectID: strp("p-busy"), UserID: moveOwner,
				Status: reliantv1.BackgroundProcessStatus_BACKGROUND_PROCESS_STATUS_RUNNING,
			}))
		},
		check: func(t *testing.T, b *core.ProjectOrgMoveBlockers) {
			assert.Equal(t, 1, b.BackgroundProcesses)
			assert.Zero(t, b.ChatsTotal)
		},
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMoveFixture(t)
			ctx := context.Background()
			f.project("p-busy", strp(moveSrc))
			f.chat("c-1", "p-busy", strp(moveSrc))
			f.trigger("t-1", "p-busy", true, nil)
			tc.setup(f)
			move := f.prepared("p-busy")

			preview, err := store.ProjectOrgMoveBlockers(ctx, f.repo.ORM(), "p-busy")
			require.NoError(t, err)
			require.False(t, preview.Empty())
			tc.check(t, preview)

			res, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
			require.ErrorIs(t, err, core.ErrProjectNotQuiescent)
			require.NotNil(t, res)
			tc.check(t, res.Blockers)

			assert.Equal(t, strp(moveSrc), f.org("projects", "p-busy"))
			assert.Equal(t, strp(moveSrc), f.org("chats", "c-1"))
			tr, err := store.GetTrigger(ctx, f.repo.ORM(), "t-1")
			require.NoError(t, err)
			assert.True(t, tr.Enabled, "a refused move pauses nothing")
			got, err := store.GetProjectOrgMove(ctx, f.repo.ORM(), move.ID)
			require.NoError(t, err)
			assert.Equal(t, core.ProjectOrgMoveStatePrepared, got.State)
		})
	}
}

// A launch holding the owner's org lock, having decided on the source org,
// commits before the move: the move then sees its run and refuses. A write
// decided on the source org after the move refuses with ErrOrgChanged.
func TestMoveProjectOrg_SerializesWithTheOwnersOrgLock(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-race", strp(moveSrc))
	f.chat("c-race", "p-race", strp(moveSrc))
	move := f.prepared("p-race")

	locked, release := make(chan struct{}), make(chan struct{})
	launchDone := make(chan error, 1)
	go func() {
		launchDone <- f.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if err := store.LockUserOrgs(ctx, f.repo.ORM(), moveOwner, OrgRead{Table: "projects", ID: "p-race", Org: strp(moveSrc)}); err != nil {
				return err
			}
			close(locked)
			<-release
			_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO workflows (id, chat_id, workflow_name, thread, state, created_at)
				VALUES ('r-race', 'c-race', 'builtin://agent', 'r-race', 2, NOW())`).Exec(ctx)
			return err
		})
	}()
	select {
	case <-locked:
	case err := <-launchDone:
		t.Fatalf("the launch ended before it held the lock: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the launch never took the org lock")
	}

	moveDone := make(chan error, 1)
	go func() {
		_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
		moveDone <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE l.locktype = 'advisory' AND NOT l.granted AND a.datname = current_database()`).Scan(ctx, &waiting)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "the move never queued on the org lock")
	select {
	case err := <-moveDone:
		t.Fatalf("the move ran while a launch held the owner's org lock: %v", err)
	default:
	}

	close(release)
	require.NoError(t, <-launchDone)
	require.ErrorIs(t, <-moveDone, core.ErrProjectNotQuiescent, "the launch committed first, so its run blocks the move")
	assert.Equal(t, strp(moveSrc), f.org("workflows", "r-race"))

	// Once the run ends, the move commits; a write that decided on the
	// source org before it is refused.
	f.exec(`UPDATE workflows SET state = 3, stop_reason = 1, completed_at = NOW() WHERE id = 'r-race'`)
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, strp(moveDst), f.org("workflows", "r-race"))
	err = f.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return store.LockUserOrgs(ctx, f.repo.ORM(), moveOwner, OrgRead{Table: "projects", ID: "p-race", Org: strp(moveSrc)})
	})
	require.True(t, errors.Is(err, ErrOrgChanged), "a decision on the source org after the move: %v", err)
	err = f.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return store.LockUserOrgs(ctx, f.repo.ORM(), moveOwner, OrgRead{Table: "chats", ID: "c-race", Org: strp(moveSrc)})
	})
	require.True(t, errors.Is(err, ErrOrgChanged), "a chat decided on in the source org after the move: %v", err)
}

// The ledger: a repeated request key is the same move, a project has one open
// move at a time, and each step follows only the states it may.
func TestProjectOrgMoves_Ledger(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-ledger", strp(moveSrc))
	req := &core.ProjectOrgMove{
		ID: uuid.NewString(), ProjectID: "p-ledger", OwnerUserID: moveOwner, ActorUserID: moveOwner,
		FromOrgID: moveSrc, ToOrgID: moveDst, RequestKey: "key-1",
	}
	first, created, err := store.InsertProjectOrgMove(ctx, f.repo.ORM(), req)
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, core.ProjectOrgMoveStatePreparing, first.State)

	retry := *req
	retry.ID = uuid.NewString()
	again, created, err := store.InsertProjectOrgMove(ctx, f.repo.ORM(), &retry)
	require.NoError(t, err)
	assert.False(t, created, "the same request key is the same move")
	assert.Equal(t, first.ID, again.ID)

	other := *req
	other.ID, other.RequestKey = uuid.NewString(), "key-2"
	_, _, err = store.InsertProjectOrgMove(ctx, f.repo.ORM(), &other)
	require.ErrorIs(t, err, core.ErrProjectOrgMoveInProgress)

	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: first.ID})
	require.ErrorIs(t, err, core.ErrProjectOrgMoveState, "a move that is not prepared does not commit")
	_, err = store.TransitionProjectOrgMove(ctx, f.repo.ORM(), first.ID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePrepared}, core.ProjectOrgMoveStateMoved, "", nil)
	require.ErrorIs(t, err, core.ErrProjectOrgMoveState)
	_, err = store.TransitionProjectOrgMove(ctx, f.repo.ORM(), uuid.NewString(),
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStateAborting, "", nil)
	require.ErrorIs(t, err, core.ErrProjectOrgMoveNotFound)

	for _, to := range []core.ProjectOrgMoveState{core.ProjectOrgMoveStateAborting, core.ProjectOrgMoveStateAborted} {
		_, err = store.TransitionProjectOrgMove(ctx, f.repo.ORM(), first.ID,
			[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing, core.ProjectOrgMoveStateAborting}, to, "control-plane refused", nil)
		require.NoError(t, err)
	}
	next, created, err := store.InsertProjectOrgMove(ctx, f.repo.ORM(), &other)
	require.NoError(t, err)
	assert.True(t, created, "an aborted move frees the project")
	assert.NotEqual(t, first.ID, next.ID)
}

// The widened share_events CHECK is validated after the migration chain, and
// admits 'moved'.
func TestShareEventsActionCheckAdmitsMoved(t *testing.T) {
	f := newMoveFixture(t)
	var validated bool
	require.NoError(t, f.raw.QueryRow(`SELECT convalidated FROM pg_constraint
		WHERE conname = 'share_events_action_check' AND conrelid = 'share_events'::regclass`).Scan(&validated))
	require.True(t, validated)
	f.exec(`INSERT INTO share_events (id, org_id, resource_kind, resource_id, owner_user_id, actor_user_id, action)
		VALUES ('se-moved', 'o', 'chat', 'c', 'u', 'u', 'moved')`)
	_, err := f.raw.Exec(`INSERT INTO share_events (id, org_id, resource_kind, resource_id, owner_user_id, actor_user_id, action)
		VALUES ('se-bogus', 'o', 'chat', 'c', 'u', 'u', 'bogus')`)
	require.Error(t, err)
}

// The member actions' constraints (chat-collaboration.md §3.1) are validated
// after the migration chain: a grant, role change or revoke names whom it is
// about, a visibility change never does, a moved row may, and only a grant or
// role change carries a level.
func TestShareEventsMemberConstraints(t *testing.T) {
	f := newMoveFixture(t)
	var validated int
	require.NoError(t, f.raw.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid = 'share_events'::regclass AND convalidated
		AND conname IN ('share_events_action_check', 'share_events_target_check', 'share_events_role_check')`).Scan(&validated))
	require.Equal(t, 3, validated)
	insert := func(id, action string, target, role any) error {
		_, err := f.raw.Exec(`INSERT INTO share_events (id, org_id, resource_kind, resource_id, owner_user_id, actor_user_id, action, target_user_id, role)
			VALUES ($1, 'o', 'chat', 'c', 'u', 'u', $2, $3, $4)`, id, action, target, role)
		return err
	}
	for _, ok := range []struct {
		action       string
		target, role any
	}{
		{"grant", "dana", "view"}, {"role_change", "dana", "manage"}, {"revoke", "dana", nil},
		{"moved", "dana", nil}, {"moved", nil, nil}, {"share", nil, nil}, {"unshare", nil, nil},
	} {
		require.NoError(t, insert("ok-"+ok.action+fmt.Sprint(ok.target), ok.action, ok.target, ok.role), "%+v", ok)
	}
	for i, bad := range []struct {
		action       string
		target, role any
	}{
		{"grant", nil, "view"}, {"revoke", nil, nil}, {"role_change", nil, "reply"}, {"share", "dana", nil},
		{"grant", "", "view"}, {"grant", "dana", "owner"}, {"revoke", "dana", "view"}, {"share", nil, "view"},
	} {
		require.Error(t, insert(fmt.Sprintf("bad-%d", i), bad.action, bad.target, bad.role), "%+v", bad)
	}
}

// A system pause that commits while the move waits on the trigger's row lock
// is kept: the move reads the trigger under its lock, so it sees the pause and
// neither claims it (org_move) nor counts it, rather than overwriting it from
// a snapshot read before the pause committed.
func TestMoveProjectOrg_KeepsAPauseCommittedWhileItWaits(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-pause", strp(moveSrc))
	f.chat("c-pause", "p-pause", strp(moveSrc))
	f.trigger("t-pause", "p-pause", true, nil)
	move := f.prepared("p-pause")

	// A system pause (Repo.PauseTrigger's shape) holds the trigger's row
	// lock, and commits only once the move is waiting behind it.
	locked, release := make(chan struct{}), make(chan struct{})
	pauseDone := make(chan error, 1)
	go func() {
		pauseDone <- f.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if err := store.LockTrigger(ctx, f.repo.ORM(), "t-pause"); err != nil {
				return err
			}
			close(locked)
			<-release
			return store.PauseTrigger(ctx, f.repo.ORM(), "t-pause", core.TriggerPausedCreatorLeftOrg)
		})
	}()
	select {
	case <-locked:
	case err := <-pauseDone:
		t.Fatalf("the pause ended before it held the trigger: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the pause never locked the trigger")
	}

	moveDone := make(chan error, 1)
	go func() {
		_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
		moveDone <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE l.locktype IN ('transactionid', 'tuple') AND NOT l.granted AND a.datname = current_database()`).Scan(ctx, &waiting)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "the move never waited on the trigger's row lock")

	close(release)
	require.NoError(t, <-pauseDone)
	require.NoError(t, <-moveDone)

	tr, err := store.GetTrigger(ctx, f.repo.ORM(), "t-pause")
	require.NoError(t, err)
	assert.Equal(t, strp(moveDst), tr.OrgID)
	assert.False(t, tr.Enabled)
	assert.Equal(t, core.TriggerPausedCreatorLeftOrg, tr.PausedReason, "the system's pause is kept, not claimed by the move")
	got, err := store.GetProjectOrgMove(ctx, f.repo.ORM(), move.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Counts.TriggersPaused, "the move paused nothing: the trigger was already paused when it read it")
}

// The preview's effects count what the commit would change, name the
// triggers it leaves needing setup, and list the machines the project keeps.
func TestProjectOrgMoveEffects_CountWhatTheMoveChanges(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src := strp(moveSrc)
	f.project("p-fx", src)
	f.exec(`UPDATE projects SET forge_project_name = 'shop' WHERE id = 'p-fx'`)
	f.chat("c-shared", "p-fx", src)
	f.chat("c-pinned", "p-fx", src)
	f.chat("c-archived", "p-fx", src)
	f.exec(`UPDATE chats SET state = $1 WHERE id = 'c-archived'`, ChatStateArchived)
	f.run("r-1", "c-shared", core.Completed())
	f.run("r-2", "c-pinned", core.Failed())
	f.share(core.ShareKindProject, "p-fx")
	f.share(core.ShareKindChat, "c-shared")
	f.exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ('c-pinned', 'dana', 'view', $1)`, moveOwner)
	f.exec(`INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', $1, $2, 'slack', 'api_key', 'Source bot', 'active'),
		       ('conn-dst', 'org', $1, $3, 'slack', 'api_key', 'Target bot', 'active'),
		       ('conn-mine', 'user', $1, NULL, 'slack', 'api_key', 'Mine', 'active')`, moveOwner, moveSrc, moveDst)
	f.trigger("t-a-org", "p-fx", true, strp("conn-org"))
	f.trigger("t-b-dst", "p-fx", true, strp("conn-dst"))
	f.trigger("t-c-mine", "p-fx", false, strp("conn-mine"))
	f.trigger("t-d-installation", "p-fx", false, nil)
	f.exec(`UPDATE triggers SET config = config || '{"installation": "4242"}'::jsonb WHERE id = 't-d-installation'`)
	f.exec(`INSERT INTO daemons (id, user_id, name, hostname) VALUES ('d-box', $1, 'Dev box', 'box'), ('d-laptop', $1, '', 'laptop')`, moveOwner)
	f.exec(`INSERT INTO project_daemons (project_id, daemon_id, path) VALUES ('p-fx', 'd-box', '/w/p-fx')`)
	f.exec(`UPDATE chats SET active_daemon_id = 'd-laptop' WHERE id IN ('c-pinned', 'c-archived')`)
	f.exec(`UPDATE chats SET active_daemon_id = 'd-box' WHERE id = 'c-shared'`)

	e, err := store.ProjectOrgMoveEffects(ctx, f.repo.ORM(), "p-fx", moveDst)
	require.NoError(t, err)
	assert.Equal(t, 3, e.Chats)
	assert.Equal(t, 2, e.Runs)
	assert.Equal(t, 4, e.Triggers)
	assert.Equal(t, 2, e.TriggersToPause)
	assert.Equal(t, 3, e.SharesToClear, "the two shares and the one grant")
	assert.Equal(t, 1, e.OrgBindingsToClear, "the target's own connection is not the source's to clear")
	assert.Equal(t, []core.ProjectOrgMoveTriggerSetup{
		{TriggerID: "t-a-org", Name: "t-a-org", Reason: core.ProjectOrgMoveSetupOrgConnection},
		{TriggerID: "t-d-installation", Name: "t-d-installation", Reason: core.ProjectOrgMoveSetupOrgGitHubInstallation},
	}, e.TriggersNeedingSetup)
	assert.Equal(t, []core.ProjectOrgMoveMachine{
		{DaemonID: "d-box", Name: "Dev box", Attached: true, PinnedChats: 1},
		{DaemonID: "d-laptop", Name: "laptop", PinnedChats: 2},
	}, e.Machines)
	assert.Equal(t, "shop", e.ForgeProjectName)

	// The preview reads what the commit then does.
	move := f.prepared("p-fx")
	res, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, e.Chats, res.Move.Counts.Chats)
	assert.Equal(t, e.Runs, res.Move.Counts.Runs)
	assert.Equal(t, e.Triggers, res.Move.Counts.Triggers)
	assert.Equal(t, e.TriggersToPause, res.Move.Counts.TriggersPaused)
	assert.Equal(t, e.SharesToClear, res.Move.Counts.SharesCleared)
	assert.Equal(t, e.OrgBindingsToClear, res.Move.Counts.BindingsCleared)
}

// The commit tells the owner's clients in its own transaction, with one
// refetch stamped with the target org; a retried commit tells them nothing
// more.
func TestMoveProjectOrg_AnnouncesTheMoveToTheOwner(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-say", strp(moveSrc))
	move := f.prepared("p-say")
	announced := func() int {
		return f.count(`SELECT count(*) FROM user_updates WHERE user_id = $1 AND project_id = 'p-say' AND update_type = $2 AND data::jsonb->>'type' = $3 AND org_id = $4`,
			moveOwner, int32(UserUpdateRefetch), string(RefetchProjectOrgMoved), moveDst)
	}
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, 1, announced())
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, 1, announced(), "a retried commit announces nothing")
}

// A trigger the move paused is turned back on only while the move's pause
// stands, and the resume is in its change history; a person's pause is not.
func TestResumeTriggerPausedBy(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-res", strp(moveSrc))
	f.trigger("t-moved", "p-res", true, nil)
	f.trigger("t-person", "p-res", false, nil)
	move := f.prepared("p-res")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	paused, err := store.ListProjectTriggersPausedBy(ctx, f.repo.ORM(), "p-res", core.TriggerPausedOrgMove)
	require.NoError(t, err)
	require.Len(t, paused, 1)
	assert.Equal(t, "t-moved", paused[0].ID)
	none, err := store.ListProjectTriggersResumedSince(ctx, f.repo.ORM(), "p-res", move.CreatedAt)
	require.NoError(t, err)
	assert.Empty(t, none)

	resumed, err := store.ResumePausedTrigger(ctx, f.repo.ORM(), "t-moved", core.TriggerPausedOrgMove, paused[0].UpdatedAt)
	require.NoError(t, err)
	assert.True(t, resumed)
	tr, err := store.GetTrigger(ctx, f.repo.ORM(), "t-moved")
	require.NoError(t, err)
	assert.True(t, tr.Enabled)
	assert.Empty(t, tr.PausedReason)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM trigger_changes WHERE trigger_id = 't-moved' AND operation = $1`, core.TriggerChangeOrgMoveResumed))
	back, err := store.ListProjectTriggersResumedSince(ctx, f.repo.ORM(), "p-res", move.CreatedAt)
	require.NoError(t, err)
	require.Len(t, back, 1, "what the move resumed, from the history")
	assert.Equal(t, "t-moved", back[0].ID)

	person, err := store.GetTrigger(ctx, f.repo.ORM(), "t-person")
	require.NoError(t, err)
	resumed, err = store.ResumePausedTrigger(ctx, f.repo.ORM(), "t-person", core.TriggerPausedOrgMove, person.UpdatedAt)
	require.NoError(t, err)
	assert.False(t, resumed, "a person's pause is theirs")
	resumed, err = store.ResumePausedTrigger(ctx, f.repo.ORM(), "t-moved", core.TriggerPausedOrgMove, paused[0].UpdatedAt)
	require.NoError(t, err)
	assert.False(t, resumed, "resuming twice resumes once")
}

// A trigger edited after the move checked it, and kept disabled (so the
// move's pause stands), is not turned on from the old check: the resume says
// it changed, and the trigger stays off until it is checked again.
func TestResumeTriggerPausedBy_AnEditSinceTheCheckWins(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-edit", strp(moveSrc))
	f.trigger("t-edit", "p-edit", true, nil)
	move := f.prepared("p-edit")
	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	paused, err := store.ListProjectTriggersPausedBy(ctx, f.repo.ORM(), "p-edit", core.TriggerPausedOrgMove)
	require.NoError(t, err)
	require.Len(t, paused, 1)
	checked := paused[0]

	// The owner edits it, still disabled, between the check and the resume.
	edited := *checked
	edited.Name = "edited while the move ran"
	require.NoError(t, triggertest.Update(ctx, f.repo, &edited))
	now, err := store.GetTrigger(ctx, f.repo.ORM(), "t-edit")
	require.NoError(t, err)
	require.Equal(t, core.TriggerPausedOrgMove, now.PausedReason, "an edit that keeps it disabled keeps the move's pause")

	resumed, err := store.ResumePausedTrigger(ctx, f.repo.ORM(), "t-edit", core.TriggerPausedOrgMove, checked.UpdatedAt)
	require.ErrorIs(t, err, core.ErrTriggerChangedSinceRead)
	assert.False(t, resumed)
	now, err = store.GetTrigger(ctx, f.repo.ORM(), "t-edit")
	require.NoError(t, err)
	assert.False(t, now.Enabled, "the edited definition is not turned on unchecked")
	assert.Zero(t, f.count(`SELECT count(*) FROM trigger_changes WHERE trigger_id = 't-edit' AND operation = $1`, core.TriggerChangeOrgMoveResumed))

	// Checked again, at its new version, it resumes.
	resumed, err = store.ResumePausedTrigger(ctx, f.repo.ORM(), "t-edit", core.TriggerPausedOrgMove, now.UpdatedAt)
	require.NoError(t, err)
	assert.True(t, resumed)
}

// An org's ledger is every move in or out of it, newest first; a person's is
// the moves they made.
func TestListProjectOrgMoves(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-l1", strp(moveSrc))
	f.project("p-l2", strp(moveSrc))
	first := f.prepared("p-l1")
	second := f.prepared("p-l2")
	byOrg, err := store.ListProjectOrgMoves(ctx, f.repo.ORM(), core.ProjectOrgMoveFilters{OrgID: moveDst})
	require.NoError(t, err)
	require.Len(t, byOrg, 2)
	assert.ElementsMatch(t, []string{first.ID, second.ID}, []string{byOrg[0].ID, byOrg[1].ID})
	mine, err := store.ListProjectOrgMoves(ctx, f.repo.ORM(), core.ProjectOrgMoveFilters{UserID: moveOwner, Limit: 1})
	require.NoError(t, err)
	assert.Len(t, mine, 1)
	none, err := store.ListProjectOrgMoves(ctx, f.repo.ORM(), core.ProjectOrgMoveFilters{OrgID: "org-elsewhere"})
	require.NoError(t, err)
	assert.Empty(t, none)
}

// An event still waiting when the project moves is skipped, with the reason,
// when it came through the source org's connection or GitHub App installation.
// Everything else waits on: the owner's own connection, a trigger with none,
// another project; and a launched event stays launched.
func TestMoveProjectOrg_SkipsWaitingEventsOfTheSourceOrg(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src := strp(moveSrc)
	f.project("p-move", src)
	f.project("p-stay", src)
	f.exec(`INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', $1, $2, 'slack', 'api_key', 'Source bot', 'active'),
		       ('conn-mine', 'user', $1, NULL, 'slack', 'api_key', 'Mine', 'active')`, moveOwner, moveSrc)
	f.trigger("t-org-bound", "p-move", true, strp("conn-org"))
	f.trigger("t-installation", "p-move", true, nil)
	f.exec(`UPDATE triggers SET kind = 'integration', config = '{"integration":"github","events":["issues.*"],"installation":"42"}' WHERE id = 't-installation'`)
	f.trigger("t-personal", "p-move", true, strp("conn-mine"))
	f.trigger("t-unbound", "p-move", true, nil)
	f.trigger("t-stay", "p-stay", true, strp("conn-org"))
	event := func(triggerID string, outcome core.TriggerEventOutcome) string {
		t.Helper()
		id := "ev-" + triggerID + "-" + string(outcome)
		created, err := store.InsertTriggerEventIfAbsent(ctx, f.repo.ORM(), &core.TriggerEvent{ID: id, TriggerID: &triggerID, UserID: moveOwner,
			Kind: core.TriggerEventKindIntegration, DedupeKey: id, OccurredAt: time.Now().UTC(), Outcome: outcome})
		require.NoError(t, err)
		require.True(t, created)
		return id
	}
	want := map[string]core.TriggerEventOutcome{
		event("t-org-bound", core.TriggerEventPending):    core.TriggerEventSkipped,
		event("t-installation", core.TriggerEventPending): core.TriggerEventSkipped,
		event("t-org-bound", core.TriggerEventLaunched):   core.TriggerEventLaunched,
		event("t-personal", core.TriggerEventPending):     core.TriggerEventPending,
		event("t-unbound", core.TriggerEventPending):      core.TriggerEventPending,
		event("t-stay", core.TriggerEventPending):         core.TriggerEventPending,
	}

	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: f.prepared("p-move").ID})
	require.NoError(t, err)
	for id, outcome := range want {
		var got, detail string
		require.NoError(t, f.raw.QueryRow(`SELECT outcome, outcome_detail FROM trigger_events WHERE id = $1`, id).Scan(&got, &detail))
		assert.Equal(t, string(outcome), got, id)
		if outcome == core.TriggerEventSkipped {
			assert.Equal(t, core.TriggerEventOrgMovedDetail, detail, id)
		} else {
			assert.Empty(t, detail, id)
		}
	}
	claimed, err := store.ClaimPendingTriggerEvent(ctx, f.repo.ORM(), "ev-t-installation-pending", nil, nil)
	require.NoError(t, err)
	assert.False(t, claimed, "no fire launches it any more")
}
