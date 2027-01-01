package db_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The org feed with chats that follow their project (visibility 'project'):
// such a chat is shared exactly while its project is shared with its org, so
// both the chat's writes and the project's report what changed for it.

type followingFeed struct {
	t    *testing.T
	repo *db.TestDB
	f    *viewertest.Fixture
}

func newFollowingFeed(t *testing.T) *followingFeed {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	return &followingFeed{t: t, repo: repo, f: viewertest.New(t, repo)}
}

func (s *followingFeed) exec(q string, args ...any) {
	s.t.Helper()
	_, err := s.repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
	require.NoError(s.t, err, q)
}

// of is the feed's rows about one resource, in sequence order.
func (s *followingFeed) of(id string) []reliantv1.OrgUpdateType {
	s.t.Helper()
	rows, err := store.OrgUpdatesSince(context.Background(), s.repo.ORM(), viewertest.OrgID, 0, 100)
	require.NoError(s.t, err)
	out := []reliantv1.OrgUpdateType{}
	for _, r := range rows {
		if r.ResourceID == id {
			out = append(out, reliantv1.OrgUpdateType(r.UpdateType))
		}
	}
	return out
}

// born inserts a chat of projectID that has visibility from the start.
func (s *followingFeed) born(id, projectID string, visibility any) {
	s.t.Helper()
	s.exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, created_at, updated_at, last_active, visibility)
		VALUES (?, 'born', ?, ?, ?, now(), now(), now(), ?)`, id, projectID, s.f.OwnerID, viewertest.OrgID, visibility)
}

func (s *followingFeed) unshareProject() {
	s.t.Helper()
	s.exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, s.f.ProjectID)
}

func (s *followingFeed) shareProject() {
	s.t.Helper()
	s.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, s.f.ProjectID)
}

const deleted = reliantv1.OrgUpdateType_ORG_UPDATE_TYPE_DELETED

var nothing = []reliantv1.OrgUpdateType{}

// A chat created already shared, on its own or by following a shared project,
// is reported when it commits; a follower of a private project is not.
func TestOrgFeed_AChatBornSharedIsReported(t *testing.T) {
	s := newFollowingFeed(t)
	s.born("born-follower", s.f.ProjectID, "project")
	s.born("born-org", s.f.ProjectID, "org")
	require.Equal(t, []reliantv1.OrgUpdateType{shared}, s.of("born-follower"))
	require.Equal(t, []reliantv1.OrgUpdateType{shared}, s.of("born-org"))

	s.unshareProject()
	s.born("born-private-follower", s.f.ProjectID, "project")
	require.Equal(t, nothing, s.of("born-private-follower"))
}

// Between its own share and its shared project's, a chat's audience does not
// change, so nothing is appended.
func TestOrgFeed_ChangingHowAChatIsSharedAppendsNothing(t *testing.T) {
	s := newFollowingFeed(t)
	s.f.FollowProject(t)
	s.exec(`UPDATE chats SET visibility = 'org', shared_at = NOW() WHERE id = ?`, s.f.ChatID)
	require.Equal(t, []reliantv1.OrgUpdateType{shared}, s.of(s.f.ChatID))
}

// A chat that starts to follow a shared project is shared; its project's
// unshare and share are the chat's too, while a private chat beside it is
// never reported.
func TestOrgFeed_AFollowingChatFollowsItsProjectsSharing(t *testing.T) {
	s := newFollowingFeed(t)
	s.born("private", s.f.ProjectID, nil)

	s.exec(`UPDATE chats SET visibility = 'project' WHERE id = ?`, s.f.PrivateChatID)
	require.Equal(t, []reliantv1.OrgUpdateType{shared}, s.of(s.f.PrivateChatID))

	s.unshareProject()
	require.Equal(t, []reliantv1.OrgUpdateType{shared, unshared}, s.of(s.f.PrivateChatID))
	s.shareProject()
	require.Equal(t, []reliantv1.OrgUpdateType{shared, unshared, shared}, s.of(s.f.PrivateChatID))
	require.Equal(t, nothing, s.of("private"))
	require.Equal(t, []reliantv1.OrgUpdateType{shared}, s.of(s.f.ChatID), "a chat shared on its own keeps its share")
}

// A follower's title and activity are reported while its project is shared,
// and not once it is private.
func TestOrgFeed_AFollowingChatsChanges(t *testing.T) {
	s := newFollowingFeed(t)
	ctx := context.Background()
	s.f.FollowProject(t)

	s.exec(`UPDATE chats SET title = 'renamed' WHERE id = ?`, s.f.ChatID)
	require.NoError(t, announce(ctx, s.repo, s.f))
	require.Equal(t, []reliantv1.OrgUpdateType{shared, changed, changed}, s.of(s.f.ChatID))

	s.unshareProject()
	s.exec(`UPDATE chats SET title = 'again' WHERE id = ?`, s.f.ChatID)
	require.NoError(t, announce(ctx, s.repo, s.f))
	require.Equal(t, []reliantv1.OrgUpdateType{shared, changed, changed, unshared}, s.of(s.f.ChatID))
}

// A deleted follower is reported, whether it is deleted itself or goes with
// its project.
func TestOrgFeed_ADeletedFollowingChat(t *testing.T) {
	s := newFollowingFeed(t)
	s.born("own-delete", s.f.ProjectID, "project")
	s.exec(`DELETE FROM chats WHERE id = ?`, "own-delete")
	require.Equal(t, []reliantv1.OrgUpdateType{shared, deleted}, s.of("own-delete"))

	s.exec(`INSERT INTO projects (id, user_id, org_id, name, path, created_at, updated_at, last_active, visibility, shared_at)
		VALUES ('doomed', ?, ?, 'doomed', '/tmp/doomed', now(), now(), now(), 'org', now())`, s.f.OwnerID, viewertest.OrgID)
	s.born("with-project", "doomed", "project")
	s.exec(`DELETE FROM projects WHERE id = 'doomed'`)
	require.Equal(t, []reliantv1.OrgUpdateType{shared, deleted}, s.of("with-project"))
}
