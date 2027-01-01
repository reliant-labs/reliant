// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A chat is stored as "the same as its project" only while its project is
// shared. These tests write such rows with SQL, as they stand whatever the
// chat_follow switch says now, and hold every action that could widen them.

// followFixture is the viewer fixture with its private chat following the
// shared project, plus a second project of the owner's.
type followFixture struct {
	t *testing.T
	*viewertest.Fixture
	chat, other string
}

func newFollowFixture(t *testing.T) *followFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	v := viewertest.New(t, repo)
	f := &followFixture{t: t, Fixture: v, chat: v.PrivateChatID, other: v.ProjectID + "-other"}
	f.exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active)
		VALUES (?, ?, 'other', '/home/owner/other', ?, NOW(), NOW(), NOW())`, f.other, f.OwnerID, viewertest.OrgID)
	f.exec(`INSERT INTO worktrees (id, name, path, branch, base_branch, project_id, is_main, created_at, updated_at, last_active)
		VALUES (?, 'main', '/home/owner/other', 'main', 'main', ?, TRUE, NOW(), NOW(), NOW())`, f.otherMain(), f.other)
	f.follow(f.chat)
	return f
}

func (f *followFixture) otherMain() string { return f.other + "-main" }

func (f *followFixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
	require.NoError(f.t, err, q)
}

func (f *followFixture) follow(chatID string) {
	f.exec(`UPDATE chats SET visibility = 'project', shared_at = NOW() WHERE id = ?`, chatID)
}

func (f *followFixture) share(projectID string) {
	f.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, projectID)
}

func (f *followFixture) attach(chatID, projectID string) {
	f.exec(`INSERT INTO chat_projects (chat_id, project_id) VALUES (?, ?)`, chatID, projectID)
}

func (f *followFixture) stored(chatID string) string {
	f.t.Helper()
	var v []string
	require.NoError(f.t, f.Repo.ORM().Bun().NewRaw(
		`SELECT COALESCE(visibility, 'private') || CASE WHEN visibility IS NULL AND shared_at IS NOT NULL THEN ' with shared_at' ELSE '' END FROM chats WHERE id = ?`,
		chatID).Scan(context.Background(), &v))
	require.Len(f.t, v, 1)
	return v[0]
}

func (f *followFixture) setProject(projectID string, action core.ShareAction) {
	f.t.Helper()
	_, err := store.ApplyShareChange(context.Background(), f.Repo.ORM(), core.ShareChange{
		Kind: core.ShareKindProject, ResourceID: projectID, OrgID: viewertest.OrgID,
		OwnerUserID: f.OwnerID, ActorUserID: f.OwnerID, Action: action,
	})
	require.NoError(f.t, err)
}

// actions is the chat's recorded share changes, oldest first.
func (f *followFixture) actions(chatID string) []core.ShareAction {
	f.t.Helper()
	events, err := store.ListShareEvents(context.Background(), f.Repo.ORM(), core.ShareKindChat, chatID)
	require.NoError(f.t, err)
	out := []core.ShareAction{}
	for i := len(events) - 1; i >= 0; i-- {
		out = append(out, events[i].Action)
	}
	return out
}

func TestUnsharingAProjectMakesFollowingChatsPrivate(t *testing.T) {
	f := newFollowFixture(t)
	// A chat of another project with this one attached, and one shared on
	// its own, which stays.
	f.share(f.other)
	attached := f.chat + "-attached"
	f.exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, created_at, updated_at, last_active)
		VALUES (?, 'attached', ?, ?, ?, NOW(), NOW(), NOW())`, attached, f.other, f.OwnerID, viewertest.OrgID)
	f.attach(attached, f.ProjectID)
	f.follow(attached)

	f.setProject(f.ProjectID, core.ShareActionUnshare)

	assert.Equal(t, "private", f.stored(f.chat))
	assert.Equal(t, "private", f.stored(attached), "a chat with the project attached")
	assert.Equal(t, "org", f.stored(f.ChatID), "a chat shared on its own stays shared")
	assert.Equal(t, []core.ShareAction{core.ShareActionUnshare}, f.actions(f.chat))
	assert.Equal(t, []core.ShareAction{core.ShareActionUnshare}, f.actions(attached))

	f.setProject(f.ProjectID, core.ShareActionShare)
	assert.Equal(t, "private", f.stored(f.chat), "sharing again reveals no chat")
	assert.Equal(t, "private", f.stored(attached), "sharing again reveals no chat")
}

// The org feed reports a chat the unshare made private, once.
func TestUnsharingReportsTheFollowingChatUnshared(t *testing.T) {
	f := newFollowFixture(t)
	ctx := context.Background()
	since, err := store.OrgUpdatesSince(ctx, f.Repo.ORM(), viewertest.OrgID, 0, 1000)
	require.NoError(t, err)
	f.setProject(f.ProjectID, core.ShareActionUnshare)
	rows, err := store.OrgUpdatesSince(ctx, f.Repo.ORM(), viewertest.OrgID, 0, 1000)
	require.NoError(t, err)
	n := 0
	for _, r := range rows[len(since):] {
		if r.ResourceID == f.chat {
			n++
		}
	}
	assert.Equal(t, 1, n, "one update for the following chat")
}

// A private project can hold no following chat; one left behind (a race, an
// older release) is not revealed when the project is shared.
func TestSharingAProjectRevealsNoLeftoverFollower(t *testing.T) {
	f := newFollowFixture(t)
	f.exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)

	f.setProject(f.ProjectID, core.ShareActionShare)

	assert.Equal(t, "private", f.stored(f.chat))
	assert.Equal(t, []core.ShareAction{core.ShareActionUnshare}, f.actions(f.chat))
}

// A share that changes nothing (the project is shared already) leaves the
// following chats as they are.
func TestSharingASharedProjectKeepsItsFollowers(t *testing.T) {
	f := newFollowFixture(t)
	f.setProject(f.ProjectID, core.ShareActionShare)
	assert.Equal(t, "project", f.stored(f.chat))
	assert.Empty(t, f.actions(f.chat))
}

func TestMovingAFollowingChatMakesItPrivate(t *testing.T) {
	f := newFollowFixture(t)
	// Into a shared project too: following is of the project it was in.
	f.share(f.other)

	moved, err := store.MoveChatToProject(context.Background(), f.Repo.ORM(), store.ChatMove{
		UserID: f.OwnerID, ChatID: f.chat, FromProjectID: f.ProjectID, ToProjectID: f.other, WorktreeID: f.otherMain(),
	})
	require.NoError(t, err)
	require.True(t, moved)

	assert.Equal(t, "private", f.stored(f.chat))
	assert.Equal(t, []core.ShareAction{core.ShareActionUnshare}, f.actions(f.chat))
}

func TestMovingASharedChatKeepsItShared(t *testing.T) {
	f := newFollowFixture(t)
	f.exec(`UPDATE chats SET visibility = 'org' WHERE id = ?`, f.chat)
	moved, err := store.MoveChatToProject(context.Background(), f.Repo.ORM(), store.ChatMove{
		UserID: f.OwnerID, ChatID: f.chat, FromProjectID: f.ProjectID, ToProjectID: f.other, WorktreeID: f.otherMain(),
	})
	require.NoError(t, err)
	require.True(t, moved)
	assert.Equal(t, "org", f.stored(f.chat))
	assert.Empty(t, f.actions(f.chat))
}

func TestAttachingAProjectToAFollowingChat(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *followFixture)
		want  string
	}{
		"a private project": {func(*followFixture) {}, "private"},
		"a shared project":  {func(f *followFixture) { f.share(f.other) }, "project"},
		"another org's shared one": {func(f *followFixture) {
			f.exec(`UPDATE projects SET org_id = ?, visibility = 'org', shared_at = NOW() WHERE id = ?`, viewertest.OtherOrgID, f.other)
		}, "private"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFollowFixture(t)
			tc.setup(f)
			require.NoError(t, store.AttachChatProject(context.Background(), f.Repo.ORM(),
				&core.ChatProject{ChatID: f.chat, ProjectID: f.other}))
			assert.Equal(t, tc.want, f.stored(f.chat))
		})
	}
}

func TestMergingProjects(t *testing.T) {
	for name, tc := range map[string]struct {
		source, target bool // shared with the org
		want           string
	}{
		"both shared":            {true, true, "project"},
		"into a private project": {true, false, "private"},
		// Only a leftover can follow a private source; the merge must not
		// reveal it.
		"from a private project": {false, true, "private"},
		"both private":           {false, false, "private"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFollowFixture(t)
			if !tc.source {
				f.exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
			}
			if tc.target {
				f.share(f.other)
			}
			_, err := store.MergeProjects(context.Background(), f.Repo.ORM(), core.ProjectMerge{
				SourceID: f.ProjectID, TargetID: f.other, ActorUserID: f.OwnerID,
				Decided:     core.ProjectDecision{OwnerUserID: f.OwnerID, OrgID: strp(viewertest.OrgID)},
				DeleteAfter: mergeNow.Add(core.ProjectDeleteWindow),
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.stored(f.chat))
			assert.Equal(t, "org", f.stored(f.ChatID), "a chat shared on its own stays shared")
		})
	}
}

// A project moving to another org also takes the following chats of other
// projects it is attached to: their project stays, and they become private.
func TestMovingAProjectsOrgMakesChatsThatAttachItPrivate(t *testing.T) {
	f := newCredFixture(t)
	f.mvProject("p-move")
	f.mvProject("p-stay")
	f.mvChat("c-attached", "p-stay")
	f.exec(`INSERT INTO chat_projects (chat_id, project_id) VALUES ('c-attached', 'p-move')`)
	f.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id IN ('p-move', 'p-stay')`)
	f.exec(`UPDATE chats SET visibility = 'project' WHERE id = 'c-attached'`)

	// The preview counts what the move clears: the project's share and the
	// attached chat's.
	effects, err := store.ProjectOrgMoveEffects(context.Background(), f.env.ORM, "p-move", mvDst)
	require.NoError(t, err)
	assert.Equal(t, 2, effects.SharesToClear)

	move := f.mvPrepared("p-move")
	res, err := f.commit(context.Background(), core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)

	assert.Equal(t, 2, res.Move.Counts.SharesCleared)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM chats WHERE id = 'c-attached' AND visibility IS NULL`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM share_events WHERE resource_id = 'c-attached' AND action = 'moved'`))
}
