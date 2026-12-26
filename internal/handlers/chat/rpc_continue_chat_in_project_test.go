package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

func TestContinueChatInProjectCopiesTextWithoutStartingRun(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true, phone_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.service.deps.Writer.SaveMessageToThread(f.ctx, sourceID, sourceID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "hello", &sourceID, nil, nil)
	require.NoError(t, err)
	_, err = f.service.deps.Writer.SaveMessageToThread(f.ctx, sourceID, sourceID, int32(pb.MessageRole_MESSAGE_ROLE_ASSISTANT), "hello back", &sourceID, nil, nil)
	require.NoError(t, err)
	continuationID := uuid.NewString()
	request := &pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, ContinuationId: &continuationID}
	result, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	require.NotEqual(t, sourceID, result.Msg.Chat.Id)
	require.Equal(t, sourceID, result.Msg.Chat.GetSourceGeneralChatId())
	require.Equal(t, destination, result.Msg.Chat.ProjectId)
	require.False(t, result.Msg.Chat.GeneralChat)
	require.False(t, result.Msg.Chat.PhoneChat, "a copy of a phone chat is a text chat")
	workflow, err := f.service.deps.Workflows.LoadWorkflow(f.ctx, result.Msg.Chat.Id)
	require.NoError(t, err)
	require.Equal(t, db.Pending(), workflow.Status)
	thread := result.Msg.Chat.Id
	messages, err := rowreads.Of(f.repo).ListMessages(f.ctx, thread, db.MessageListOptions{Thread: &thread})
	require.NoError(t, err)
	require.Len(t, messages, 3)
	blocks, err := rowreads.Of(f.repo).ListContentBlocks(f.ctx, messages[0].ID)
	require.NoError(t, err)
	require.Equal(t, "hello", *blocks[0].Content)
	blocks, err = rowreads.Of(f.repo).ListContentBlocks(f.ctx, messages[1].ID)
	require.NoError(t, err)
	require.Equal(t, "hello back", *blocks[0].Content)
	require.Equal(t, sourceProject, f.row(sourceID).ProjectID)
	again, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	require.Equal(t, result.Msg.Chat.Id, again.Msg.Chat.Id)
}

func TestContinueChatInProjectCopiesTranscriptAcrossCompactions(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)

	save := func(role pb.MessageRole, text string, style *int32) *db.Message {
		t.Helper()
		m, err := f.service.deps.Writer.SaveMessageToThread(f.ctx, sourceID, sourceID, int32(role), text, &sourceID, nil, style)
		require.NoError(t, err)
		return m
	}
	hidden := int32(pb.DisplayStyle_DISPLAY_STYLE_HIDDEN)
	save(pb.MessageRole_MESSAGE_ROLE_USER, "first question", nil)
	save(pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "first answer", nil)
	summary := save(pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "first summary", &hidden)
	_, err = f.service.threads.Compact(f.ctx, sourceID, summary.ID)
	require.NoError(t, err)
	save(pb.MessageRole_MESSAGE_ROLE_USER, "second question", nil)
	save(pb.MessageRole_MESSAGE_ROLE_SYSTEM, "system instruction", nil)
	summary = save(pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "second summary", &hidden)
	_, err = f.service.threads.Compact(f.ctx, sourceID, summary.ID)
	require.NoError(t, err)
	save(pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "second answer", nil)
	save(pb.MessageRole_MESSAGE_ROLE_USER, "hidden user text", &hidden)

	result, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination}))
	require.NoError(t, err)
	thread := result.Msg.Chat.Id
	messages, err := rowreads.Of(f.repo).ListMessages(f.ctx, thread, db.MessageListOptions{Thread: &thread})
	require.NoError(t, err)
	require.Len(t, messages, 5) // Four visible turns and the hidden continuation note.
	for i, want := range []string{"first question", "first answer", "second question", "second answer"} {
		blocks, err := rowreads.Of(f.repo).ListContentBlocks(f.ctx, messages[i].ID)
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		require.Equal(t, want, *blocks[0].Content)
	}
	require.Equal(t, pb.MessageRole_MESSAGE_ROLE_SYSTEM, messages[4].Role)
	require.Equal(t, pb.DisplayStyle_DISPLAY_STYLE_HIDDEN, *messages[4].DisplayStyle)
}

// General chats cannot be branched through the RPC, but legacy or inconsistent
// history must not let a continuation copy messages from another chat.
func TestContinueChatInProjectRejectsInheritedHistory(t *testing.T) {
	f := newMoveFixture(t)
	project, worktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	parentID := f.chat(project, worktree, nil)
	sourceID := f.chat(project, worktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	parent, err := f.service.deps.Writer.SaveMessageToThread(f.ctx, parentID, parentID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "inherited", &parentID, nil, nil)
	require.NoError(t, err)
	sourceWindow, err := store.GetLatestContextWindow(f.ctx, f.repo.ORM(), sourceID)
	require.NoError(t, err)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE context_windows SET parent_context_window_id = ?, fork_at_message_id = ? WHERE id = ?`, parent.ContextWindowID, parent.ID, sourceWindow.ID).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination}))
	requireCode(t, err, connect.CodeFailedPrecondition)
}

func TestContinueChatInProjectMachineSelection(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	chosen := f.machine(moveUser, "chosen")
	other := f.machine(moveUser, "other")
	foreign := f.machine("other-user", "foreign")
	f.install(destination, chosen, "/work/destination")

	request := &pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, DaemonId: &chosen}
	result, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	row := f.row(result.Msg.Chat.Id)
	require.Equal(t, chosen, launch.RunMachine(row), "pending launch must use the pinned machine")
	require.False(t, row.NoMachine)
	workflow, err := f.service.deps.Workflows.LoadWorkflow(f.ctx, row.ID)
	require.NoError(t, err)
	require.Equal(t, db.Pending(), workflow.Status)
	request.ContinuationId = &row.ID
	again, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	require.Equal(t, row.ID, again.Msg.Chat.Id)

	for _, tc := range []struct {
		name string
		id   string
		code connect.Code
	}{{"foreign", foreign, connect.CodeNotFound}, {"not installed", other, connect.CodeFailedPrecondition}} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, DaemonId: &tc.id}))
			requireCode(t, err, tc.code)
		})
	}

	noMachine := true
	without, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, NoMachine: &noMachine}))
	require.NoError(t, err)
	require.True(t, f.row(without.Msg.Chat.Id).NoMachine)
	_, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, NoMachine: &noMachine, DaemonId: &chosen}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE projects SET no_checkout = true WHERE id = ?`, destination).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, DaemonId: &chosen}))
	requireCode(t, err, connect.CodeFailedPrecondition)
	without, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination}))
	require.NoError(t, err)
	require.True(t, f.row(without.Msg.Chat.Id).NoMachine)
}

func TestContinueChatInProjectRejectsOtherUsersProject(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project("other-user", "private")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination}))
	requireCode(t, err, connect.CodeNotFound)
}
