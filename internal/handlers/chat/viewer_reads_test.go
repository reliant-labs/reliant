package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for ChatService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat or a project, asked as the owner, a viewer
// of the shared chat and an outsider, answers per viewertest.Matrix: the
// read-only chat to a viewer, and for everything else exactly what an
// outsider gets.
func TestChatServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	// Exercise ownership checks against the real access service, not its mock.
	svc.deps.Chats = chataccess.NewFromORM(repo.ORM())
	viewertest.RunService(t, f, svc, "reliant.v1.ChatService", nil)

	t.Run("continuation refuses a viewer and an outsider", func(t *testing.T) {
		request := &pb.ContinueChatInProjectRequest{ChatId: f.ChatID, ProjectId: f.ProjectID}
		for _, ctx := range []struct {
			name string
			ctx  context.Context
		}{{"viewer", f.Viewer}, {"outsider", f.Outsider}} {
			t.Run(ctx.name, func(t *testing.T) {
				_, err := svc.ContinueChatInProject(ctx.ctx, connect.NewRequest(request))
				require.Equal(t, connect.CodeNotFound, svcerr.Code(err))
				require.Equal(t, "chat not found", svcerr.ToConnect(err).Message())
			})
		}
	})
}

// The same matrix for a shared chat that is shared by following its project: a
// viewer is answered exactly as for one shared on its own.
func TestChatServiceViewerMatrixForAFollowingChat(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	f.FollowProject(t)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	svc.deps.Chats = chataccess.NewFromORM(repo.ORM())
	viewertest.RunService(t, f, svc, "reliant.v1.ChatService", nil)
}
