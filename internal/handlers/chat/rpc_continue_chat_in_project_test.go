package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/stretchr/testify/require"
)

func TestContinueChatInProjectCopiesTextWithoutStartingRun(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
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
	workflow, err := f.service.deps.Workflows.LoadWorkflow(f.ctx, result.Msg.Chat.Id)
	require.NoError(t, err)
	require.Equal(t, db.Pending(), workflow.Status)
	thread := result.Msg.Chat.Id
	messages, err := f.repo.ListMessages(f.ctx, thread, db.MessageListOptions{Thread: &thread})
	require.NoError(t, err)
	require.Len(t, messages, 3)
	blocks, err := f.repo.ListContentBlocks(f.ctx, messages[0].ID)
	require.NoError(t, err)
	require.Equal(t, "hello", *blocks[0].Content)
	blocks, err = f.repo.ListContentBlocks(f.ctx, messages[1].ID)
	require.NoError(t, err)
	require.Equal(t, "hello back", *blocks[0].Content)
	require.Equal(t, sourceProject, f.row(sourceID).ProjectID)
	again, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	require.Equal(t, result.Msg.Chat.Id, again.Msg.Chat.Id)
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
