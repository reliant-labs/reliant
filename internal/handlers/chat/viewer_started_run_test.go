package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A run an agent starts from a shared chat is a chat of its own, and sharing
// the first one shares nothing of it: a viewer, someone named on its project,
// and a member at any level, who names it is refused as if it were not there.
func TestSharingAChatSharesNoRunItStarted(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	run := f.SeedStartedRun(t)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))

	reads := map[string]func(context.Context) error{
		"GetChat": func(ctx context.Context) error {
			_, err := svc.GetChat(ctx, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: run}))
			return err
		},
		"ListMessages": func(ctx context.Context) error {
			_, err := svc.ListMessages(ctx, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: run}))
			return err
		},
		"GetWorkflowExecutions": func(ctx context.Context) error {
			_, err := svc.GetWorkflowExecutions(ctx, connect.NewRequest(&reliantv1.GetWorkflowExecutionsRequest{ChatId: run}))
			return err
		},
		"ListStepExecutions": func(ctx context.Context) error {
			_, err := svc.ListStepExecutions(ctx, connect.NewRequest(&reliantv1.ListStepExecutionsRequest{ChatId: run}))
			return err
		},
	}
	refused := func(t *testing.T, who string) {
		t.Helper()
		_, err := svc.GetChat(f.Viewer, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: f.ChatID}))
		require.NoError(t, err, "%s reads the shared chat", who)
		for name, read := range reads {
			require.Equal(t, connect.CodeNotFound, svcerr.Code(read(f.Viewer)), "%s, %s", who, name)
		}
		_, err = svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID, ThreadId: &run}))
		require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%s, the run's thread through the shared chat", who)
	}
	for name, read := range reads {
		require.NoError(t, read(f.Owner), "the owner, %s", name)
	}
	refused(t, "viewer")
	t.Run("named on the private project", func(t *testing.T) {
		f.NameViewer(t)
		refused(t, "someone named on the project")
	})
	for _, role := range []core.ChatMemberRole{core.ChatMemberView, core.ChatMemberReply, core.ChatMemberManage} {
		f.GrantOnSharedChat(t, role)
		refused(t, "member at "+string(role))
	}
}
