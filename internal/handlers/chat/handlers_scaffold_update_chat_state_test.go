package chat_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	chat "github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/projectaccess"
)

func TestUpdateChatState_Generated(t *testing.T) {
	t.Parallel()

	svc := chat.NewTestChat(t, chat.WithChatDeps(chat.Deps{Attendance: &chat.MockChatAttendance{}, Locks: &chat.MockLocks{}, Plans: &chat.MockPlans{}, ChatProjects: &chat.MockChatProjects{}, Writer: &chat.MockMessageWriter{}, ChatLists: &chat.MockChatLists{}, StepExecutions: &chat.MockStepExecutions{}, LastRequests: &chat.MockLastRequests{}, TriggerReads: &chat.MockTriggerReads{}, MessageReads: &chat.MockMessageReads{}, ContentBlockReads: &chat.MockContentBlockReads{}, Repo: newChatRepo(), Projects: &projectaccess.MockService{}, Chats: chataccesstest.For(newChatRepo())}))

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateChatStateRequest, pb.UpdateChatStateResponse]{
		{
			Name:    "chat_id is required",
			Req:     connect.NewRequest(&pb.UpdateChatStateRequest{State: pb.ChatState_CHAT_STATE_ARCHIVED}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "only idle and archived are user transitions",
			Req:     connect.NewRequest(&pb.UpdateChatStateRequest{ChatId: ownChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "unknown chat is not found",
			Req:     connect.NewRequest(&pb.UpdateChatStateRequest{ChatId: missingChatID, State: pb.ChatState_CHAT_STATE_ARCHIVED}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name:    "another user's chat is not found",
			Req:     connect.NewRequest(&pb.UpdateChatStateRequest{ChatId: otherChatID, State: pb.ChatState_CHAT_STATE_ARCHIVED}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
	}, svc.UpdateChatState)
}
