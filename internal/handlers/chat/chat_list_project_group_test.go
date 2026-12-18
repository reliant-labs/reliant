package chat

import (
	"context"
	"sort"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A group chat lives under its group (project groups, owner 2026-12-16):
// ListChats' project_group_id lists the caller's chats started on one group,
// whichever member is their primary, with the main workspaces of their
// projects, and refuses to be narrowed by a project.
func TestListChats_ProjectGroup(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	svc := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	base := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	p1, main1 := newInvariantTestProject(t, ctx, repo, true)
	p2, main2 := newInvariantTestProject(t, ctx, repo, true)
	p3, _ := newInvariantTestProject(t, ctx, repo, true)
	group, otherGroup := "group-"+uuid.NewString(), "group-"+uuid.NewString()

	n := 0
	newChat := func(userID, projectID string, groupID *string) string {
		t.Helper()
		n++
		id := uuid.NewString()
		at := base.Add(time.Duration(n) * time.Minute)
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: id, Title: "chat", ProjectID: projectID, UserID: userID, ProjectGroupID: groupID,
			State: db.ChatStateIdle, CreatedAt: at, UpdatedAt: at, LastActive: at,
		}))
		return id
	}
	// The group's chats, on two primaries, oldest first.
	g1 := newChat("test-user", p1, &group)
	g2 := newChat("test-user", p2, &group)
	g3 := newChat("test-user", p1, &group)
	// Not the group's: a one-project chat on a member, another group's chat,
	// and another user's chat on the same group id.
	plain := newChat("test-user", p1, nil)
	newChat("test-user", p3, &otherGroup)
	othersProject := "others-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: othersProject, UserID: "other-user", Name: "theirs", Path: "/p/" + othersProject,
		CreatedAt: base, UpdatedAt: base, LastActive: base,
	}))
	newChat("other-user", othersProject, &group)

	list := func(req *reliantv1.ListChatsRequest) *reliantv1.ListChatsResponse {
		t.Helper()
		resp, err := svc.ListChats(ctx, connect.NewRequest(req))
		require.NoError(t, err)
		return resp.Msg
	}
	ids := func(msg *reliantv1.ListChatsResponse) []string {
		out := make([]string, 0, len(msg.Chats))
		for _, c := range msg.Chats {
			out = append(out, c.Id)
		}
		return out
	}
	mainsOf := func(msg *reliantv1.ListChatsResponse) []string {
		var out []string
		for _, w := range msg.MainWorktrees {
			out = append(out, w.Id)
		}
		sort.Strings(out)
		return out
	}
	sorted := func(in ...string) []string {
		sort.Strings(in)
		return in
	}

	t.Run("the group's chats on every primary, newest first", func(t *testing.T) {
		got := list(&reliantv1.ListChatsRequest{ProjectGroupId: &group})
		assert.Equal(t, []string{g3, g2, g1}, ids(got), "only the caller's chats of this group")
		assert.Equal(t, int32(3), got.Total)
		for _, c := range got.Chats {
			assert.Equal(t, group, c.GetProjectGroupId())
		}
		assert.Equal(t, sorted(main1, main2), mainsOf(got), "the main workspace of each listed chat's project")

		limited := list(&reliantv1.ListChatsRequest{ProjectGroupId: &group, Limit: ptr.Of(int32(2))})
		assert.Equal(t, []string{g3, g2}, ids(limited), "limited like any chat list")
	})

	t.Run("a member's project list still holds its group chats", func(t *testing.T) {
		// v1 clients read a group chat under its primary, as before.
		assert.Equal(t, []string{plain, g3, g1}, ids(list(&reliantv1.ListChatsRequest{ProjectId: p1})))
	})

	t.Run("a group with no chats of the caller lists nothing, never every project", func(t *testing.T) {
		none := "group-" + uuid.NewString()
		got := list(&reliantv1.ListChatsRequest{ProjectGroupId: &none})
		assert.Empty(t, got.Chats)
		assert.Empty(t, got.MainWorktrees, "no chats, no main workspaces")
	})

	t.Run("an empty id is unset", func(t *testing.T) {
		empty := ""
		got := list(&reliantv1.ListChatsRequest{ProjectId: p2, ProjectGroupId: &empty})
		assert.Equal(t, []string{g2}, ids(got))
	})

	t.Run("a project never narrows a group", func(t *testing.T) {
		_, err := svc.ListChats(ctx, connect.NewRequest(&reliantv1.ListChatsRequest{ProjectGroupId: &group, ProjectId: p1}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		_, err = svc.ListChats(ctx, connect.NewRequest(&reliantv1.ListChatsRequest{ProjectGroupId: &group, ProjectIds: []string{p1, p2}}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	})
}
