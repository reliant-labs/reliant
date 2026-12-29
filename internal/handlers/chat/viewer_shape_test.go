package chat

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// What a viewer of a shared chat is answered (control-plane
// docs/design/org-sharing.md §4): the chat marked viewer_access without the
// owner's composer, workspace or machine; the transcript with every tool
// input and no tool result; and reading it changes nothing of the owner's
// (unread, last_active, updated_at) and wakes no machine.
func TestViewerReadsAreReadOnlyAndRedacted(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	router := &wakeRecordingRouter{Recorder: &toolexectest.Recorder{}}
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Router: router, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	require.NoError(t, rowreads.WithRepo(repo).UpdateChatUnread(f.Owner, f.ChatID, true, "test"))
	before, err := store.GetChatRow(context.Background(), repo.ORM(), f.ChatID)
	require.NoError(t, err)

	got, err := svc.GetChat(f.Viewer, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	chat := got.Msg.Chat
	assert.True(t, chat.GetViewerAccess())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_ORG, chat.GetVisibility())
	assert.NotEmpty(t, chat.GetSharedAt())
	assert.Equal(t, f.OwnerID, chat.GetUserId(), "whose chat it is")
	assert.Nil(t, chat.Selection)
	assert.Nil(t, chat.Worktree)
	assert.Nil(t, chat.ActiveDaemonId)
	assert.False(t, chat.GetUnread(), "the owner's unread flag is theirs")

	own, err := svc.GetChat(f.Owner, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	assert.False(t, own.Msg.Chat.GetViewerAccess())
	assert.True(t, own.Msg.Chat.GetUnread())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_ORG, own.Msg.Chat.GetVisibility())

	for _, mode := range []*reliantv1.ToolBodyMode{nil, reliantv1.ToolBodyMode_TOOL_BODY_MODE_FULL.Enum(), reliantv1.ToolBodyMode_TOOL_BODY_MODE_STUB.Enum()} {
		viewed, err := svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID, ToolBodies: mode}))
		require.NoError(t, err)
		blocks := blocksByID(viewed.Msg.Messages)
		result := blocks[f.Transcript.ResultBlockID]
		require.NotNil(t, result, "the result block is listed")
		assert.Nil(t, result.Content, "a viewer never gets a tool result, mode %v", mode)
		assert.True(t, result.GetBodyElided())
		assert.Equal(t, int64(len(f.Transcript.Result)), result.GetBodySize())
		if mode == nil {
			assert.Equal(t, f.Transcript.DoneInput, blocks[f.Transcript.DoneCallBlockID].GetInput(), "a tool input is whole")
		}
	}
	owned, err := svc.ListMessages(f.Owner, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	assert.NotEmpty(t, blocksByID(owned.Msg.Messages)[f.Transcript.ResultBlockID].GetContent(), "the owner reads the result")

	_, err = svc.ListChatPlans(f.Viewer, connect.NewRequest(&reliantv1.ListChatPlansRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	_, err = svc.GetWorkflowExecutions(f.Viewer, connect.NewRequest(&reliantv1.GetWorkflowExecutionsRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	_, err = svc.ListStepExecutions(f.Viewer, connect.NewRequest(&reliantv1.ListStepExecutionsRequest{ChatId: f.ChatID}))
	require.NoError(t, err)

	after, err := store.GetChatRow(context.Background(), repo.ORM(), f.ChatID)
	require.NoError(t, err)
	assert.Equal(t, before.Unread, after.Unread, "reading does not clear the owner's unread")
	assert.True(t, before.LastActive.Equal(after.LastActive), "reading does not bump last_active")
	assert.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "reading does not touch the row")
	assert.Empty(t, router.selectors, "a viewer's read never wakes a machine")

	// A tool result a viewer's transcript left out cannot be fetched either
	// (TestViewerExpandsStubInputsButNeverResults covers the body fetch).
	_, err = svc.GetToolResult(f.Viewer, connect.NewRequest(&reliantv1.GetToolResultRequest{ChatId: f.ChatID, ToolCallId: f.Transcript.DoneCallID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "GetToolResult: %v", err)
}

// A chat that is not shared, in a shared project, is the owner's alone: a
// project's sharing never shares a chat in it.
func TestUnsharedChatInASharedProjectIsPrivate(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	_, err := svc.GetChat(f.Viewer, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: f.PrivateChatID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.PrivateChatID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// A STUB transcript leaves a large tool input out (body_elided), so a viewer
// can only read it by expanding it: GetContentBlockBodies gives a viewer
// exactly what their FULL read shows, the call's whole input, and never a
// tool result, which comes back in not_found as an id that is not there.
func TestViewerExpandsStubInputsButNeverResults(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))

	stub, err := svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{
		ChatId: f.ChatID, ToolBodies: reliantv1.ToolBodyMode_TOOL_BODY_MODE_STUB.Enum(),
	}))
	require.NoError(t, err)
	call := blocksByID(stub.Msg.Messages)[f.Transcript.DoneCallBlockID]
	require.NotNil(t, call)
	require.True(t, call.GetBodyElided(), "a large completed input is left out of a STUB read")

	bodies, err := svc.GetContentBlockBodies(f.Viewer, connect.NewRequest(&reliantv1.GetContentBlockBodiesRequest{
		ChatId: f.ChatID, BlockIds: []string{f.Transcript.DoneCallBlockID, f.Transcript.ResultBlockID},
	}))
	require.NoError(t, err)
	require.Len(t, bodies.Msg.GetBodies(), 1)
	assert.Equal(t, f.Transcript.DoneCallBlockID, bodies.Msg.GetBodies()[0].GetBlockId())
	assert.Equal(t, f.Transcript.DoneInput, bodies.Msg.GetBodies()[0].GetInput(), "the viewer expands the whole input")
	assert.Equal(t, []string{f.Transcript.ResultBlockID}, bodies.Msg.GetNotFound(), "a tool result is never a viewer's")
	for _, full := range []bool{false, true} {
		got, err := svc.GetContentBlockBodies(f.Viewer, connect.NewRequest(&reliantv1.GetContentBlockBodiesRequest{
			ChatId: f.ChatID, BlockIds: []string{f.Transcript.ResultBlockID}, Full: &full,
		}))
		require.NoError(t, err)
		assert.Empty(t, got.Msg.GetBodies(), "full=%v", full)
	}

	owned, err := svc.GetContentBlockBodies(f.Owner, connect.NewRequest(&reliantv1.GetContentBlockBodiesRequest{
		ChatId: f.ChatID, BlockIds: []string{f.Transcript.ResultBlockID}, Full: ptr.Of(true),
	}))
	require.NoError(t, err)
	require.Len(t, owned.Msg.GetBodies(), 1)
	assert.Equal(t, f.Transcript.Result, owned.Msg.GetBodies()[0].GetContent(), "the owner reads the result")

	_, err = svc.GetContentBlockBodies(f.Outsider, connect.NewRequest(&reliantv1.GetContentBlockBodiesRequest{
		ChatId: f.ChatID, BlockIds: []string{f.Transcript.DoneCallBlockID},
	}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "an outsider: %v", err)
}

// A hidden message (a compaction summary, a mailbox envelope, a sub-agent's
// result body) is never in the transcript, so no read that serves a viewer
// shows any of it: not the transcript, not a body fetch by block id, not a
// scroll-back. The owner still reads it where they always could.
func TestViewerNeverReadsAHiddenMessage(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	hidden := f.Hidden
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))

	for _, mode := range []*reliantv1.ToolBodyMode{nil, reliantv1.ToolBodyMode_TOOL_BODY_MODE_FULL.Enum(), reliantv1.ToolBodyMode_TOOL_BODY_MODE_STUB.Enum()} {
		got, err := svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID, ToolBodies: mode}))
		require.NoError(t, err)
		wire, err := protojson.Marshal(got.Msg)
		require.NoError(t, err)
		assert.NotContains(t, string(wire), hidden.Secret, "ListMessages, mode %v", mode)
	}

	for _, full := range []bool{false, true} {
		got, err := svc.GetContentBlockBodies(f.Viewer, connect.NewRequest(&reliantv1.GetContentBlockBodiesRequest{
			ChatId: f.ChatID, BlockIds: []string{hidden.BlockID}, Full: &full,
		}))
		require.NoError(t, err)
		assert.Empty(t, got.Msg.GetBodies(), "a hidden block's body, full=%v", full)
		assert.Equal(t, []string{hidden.BlockID}, got.Msg.GetNotFound())
	}
}

// A viewer's scroll-back carries no error payloads: they are raw failure
// text, which a viewer's live ERROR updates leave out too.
func TestViewerScrollBackCarriesNoErrors(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	require.NoError(t, chatupdates.Over(repo).CreateChatUpdate(context.Background(), f.ChatID, db.UpdateTypeError, "err-1",
		`{"update_type":"error","id":"err-1","error_message":"exit 1: SECRET=hunter2","thread":"`+f.Transcript.ThreadID+`"}`))
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	before := int64(1 << 40)
	got, err := svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID, BeforeSeq: &before}))
	require.NoError(t, err)
	assert.Empty(t, got.Msg.GetErrors(), "a viewer's scroll-back carries no errors")
	owned, err := svc.ListMessages(f.Owner, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID, BeforeSeq: &before}))
	require.NoError(t, err)
	require.NotEmpty(t, owned.Msg.GetErrors(), "the owner's scroll-back carries the error")
}
