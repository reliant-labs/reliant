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

func TestMarkUnreadChat_Generated(t *testing.T) {
	t.Parallel()

	svc := chat.NewTestChat(t, chat.WithChatDeps(chat.Deps{Attendance: &chat.MockChatAttendance{}, Locks: &chat.MockLocks{}, Plans: &chat.MockPlans{}, ChatProjects: &chat.MockChatProjects{}, Writer: &chat.MockMessageWriter{}, ChatLists: &chat.MockChatLists{}, StepExecutions: &chat.MockStepExecutions{}, LastRequests: &chat.MockLastRequests{}, TriggerReads: &chat.MockTriggerReads{}, MessageReads: &chat.MockMessageReads{}, ContentBlockReads: &chat.MockContentBlockReads{}, Repo: newChatRepo(), Projects: &projectaccess.MockService{}, Chats: chataccesstest.For(newChatRepo())}))

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.MarkUnreadChatRequest, pb.MarkUnreadChatResponse]{
		{
			Name:    "chat_id is required",
			Req:     connect.NewRequest(&pb.MarkUnreadChatRequest{}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "unknown chat is not found",
			Req:     connect.NewRequest(&pb.MarkUnreadChatRequest{ChatId: missingChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name:    "another user's chat is not found",
			Req:     connect.NewRequest(&pb.MarkUnreadChatRequest{ChatId: otherChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name:    "an archived chat cannot be marked unread",
			Req:     connect.NewRequest(&pb.MarkUnreadChatRequest{ChatId: archivedChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeFailedPrecondition,
		},
	}, svc.MarkUnreadChat)
}
