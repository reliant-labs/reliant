package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// Search finds a group chat where the list files it (project groups, owner
// 2026-12-16): SearchChats' project_group_id searches the caller's chats
// started on one group, whichever member is their primary, as ListChats'
// does; project_ids searches several projects at once, as ListChats'
// does; and a project never narrows a group.
func TestSearchChats_ProjectGroup(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	svc := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM())}}

	base := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	p1, _ := newInvariantTestProject(t, ctx, repo, true)
	p2, _ := newInvariantTestProject(t, ctx, repo, true)
	p3, _ := newInvariantTestProject(t, ctx, repo, true)
	group, otherGroup := "group-"+uuid.NewString(), "group-"+uuid.NewString()

	n := 0
	newChat := func(userID, projectID, title string, groupID *string) string {
		t.Helper()
		n++
		id := uuid.NewString()
		at := base.Add(time.Duration(n) * time.Minute)
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: id, Title: title, ProjectID: projectID, UserID: userID, ProjectGroupID: groupID,
			State: db.ChatStateIdle, CreatedAt: at, UpdatedAt: at, LastActive: at,
		}))
		return id
	}
	// The group's matching chats, on two primaries, oldest first, and one
	// that does not match the query.
	g1 := newChat("test-user", p1, "needle one", &group)
	g2 := newChat("test-user", p2, "needle two", &group)
	newChat("test-user", p1, "haystack", &group)
	// Matching chats that are not the group's: a one-project chat on a
	// member, another group's chat, and another user's chat on the same group
	// id in a project of their own.
	plain := newChat("test-user", p1, "needle plain", nil)
	other := newChat("test-user", p3, "needle other group", &otherGroup)
	othersProject := "others-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: othersProject, UserID: "other-user", Name: "theirs", Path: "/p/" + othersProject,
		CreatedAt: base, UpdatedAt: base, LastActive: base,
	}))
	newChat("other-user", othersProject, "needle theirs", &group)

	search := func(req *reliantv1.SearchChatsRequest) []string {
		t.Helper()
		req.Query = "needle"
		resp, err := svc.SearchChats(ctx, connect.NewRequest(req))
		require.NoError(t, err)
		out := make([]string, 0, len(resp.Msg.Chats))
		for _, c := range resp.Msg.Chats {
			out = append(out, c.Id)
		}
		assert.Equal(t, int32(len(out)), resp.Msg.Total)
		return out
	}

	t.Run("the group's chats on every primary, newest first, only the caller's", func(t *testing.T) {
		assert.Equal(t, []string{g2, g1}, search(&reliantv1.SearchChatsRequest{ProjectGroupId: &group}))
	})

	t.Run("another user searching the same group id finds none of the caller's chats", func(t *testing.T) {
		otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, "intruder")
		resp, err := svc.SearchChats(otherCtx, connect.NewRequest(&reliantv1.SearchChatsRequest{Query: "needle", ProjectGroupId: &group}))
		require.NoError(t, err)
		assert.Empty(t, resp.Msg.Chats, "a group id finds only the caller's own chats")
	})

	t.Run("a group with no chats of the caller finds nothing, never every project", func(t *testing.T) {
		none := "group-" + uuid.NewString()
		assert.Empty(t, search(&reliantv1.SearchChatsRequest{ProjectGroupId: &none}))
	})

	t.Run("an empty id is unset", func(t *testing.T) {
		empty := ""
		assert.Equal(t, []string{plain, g1}, search(&reliantv1.SearchChatsRequest{ProjectId: p1, ProjectGroupId: &empty}))
	})

	t.Run("project_ids searches several projects, with project_id", func(t *testing.T) {
		assert.Equal(t, []string{other, plain, g2, g1}, search(&reliantv1.SearchChatsRequest{ProjectIds: []string{p1, p2, p3}}))
		assert.Equal(t, []string{other, g2}, search(&reliantv1.SearchChatsRequest{ProjectId: p2, ProjectIds: []string{p3}}))
		assert.Empty(t, search(&reliantv1.SearchChatsRequest{ProjectIds: []string{othersProject}}), "another user's project finds none of theirs")
	})

	t.Run("a project never narrows a group", func(t *testing.T) {
		for _, req := range []*reliantv1.SearchChatsRequest{
			{Query: "needle", ProjectGroupId: &group, ProjectId: p1},
			{Query: "needle", ProjectGroupId: &group, ProjectIds: []string{p1, p2}},
			// Refused before the query is read: an empty query is no way past it.
			{ProjectGroupId: &group, ProjectId: p1},
		} {
			_, err := svc.SearchChats(ctx, connect.NewRequest(req))
			assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		}
		_, err := svc.SearchChats(ctx, connect.NewRequest(&reliantv1.SearchChatsRequest{Query: "needle", ProjectIds: []string{p1, ""}}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "no empty id in project_ids")
	})
}
