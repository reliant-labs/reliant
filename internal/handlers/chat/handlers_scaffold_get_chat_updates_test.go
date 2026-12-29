package chat_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/db"
	chat "github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/projectaccess"
)

func TestGetChatUpdates_Generated(t *testing.T) {
	t.Parallel()

	repo := newChatRepo()
	repo.GetUpdatesSinceFunc = func(_ context.Context, chatID string, sinceSeq int64, _ int) ([]db.ChatUpdate, error) {
		require.Equal(t, ownChatID, chatID)
		require.Equal(t, int64(3), sinceSeq)
		return nil, nil
	}
	repo.GetLatestUpdateSequenceFunc = func(_ context.Context, chatID string) (int64, error) {
		return 7, nil
	}
	repo.GetChatCompactedThroughFunc = func(context.Context, string) (int64, error) { return 0, nil }
	svc := chat.NewTestChat(t, chat.WithChatDeps(chat.Deps{Attendance: &chat.MockChatAttendance{}, Locks: &chat.MockLocks{}, Plans: &chat.MockPlans{}, Writer: &chat.MockMessageWriter{}, ChatLists: &chat.MockChatLists{}, StepExecutions: &chat.MockStepExecutions{}, LastRequests: &chat.MockLastRequests{}, TriggerReads: &chat.MockTriggerReads{}, MessageReads: &chat.MockMessageReads{}, ContentBlockReads: &chat.MockContentBlockReads{}, Repo: repo, Projects: &projectaccess.MockService{}, Chats: chataccesstest.For(repo), Questions: &chat.MockQuestions{}, Spawns: &chat.MockSpawns{}, ChatProjects: &chat.MockChatProjects{}, Selections: &chatselection.MockStore{}, Mailbox: &chat.MockMailbox{}, AgentMessages: &chat.MockAgentMessages{}, Messages: &chat.MockMessages{}, ToolBlocks: &chat.MockToolBlocks{}, Senders: &chat.MockSenders{}}))

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetChatUpdatesRequest, pb.GetChatUpdatesResponse]{
		{
			Name:    "chat_id is required",
			Req:     connect.NewRequest(&pb.GetChatUpdatesRequest{}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "unknown chat is not found",
			Req:     connect.NewRequest(&pb.GetChatUpdatesRequest{ChatId: missingChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name:    "another user's chat is not found",
			Req:     connect.NewRequest(&pb.GetChatUpdatesRequest{ChatId: otherChatID}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name: "the caller's chat reports its latest sequence",
			Req:  connect.NewRequest(&pb.GetChatUpdatesRequest{ChatId: ownChatID, SinceSeq: 3}),
			Ctx:  chat.AuthedContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.GetChatUpdatesResponse]) {
				require.Empty(t, resp.Msg.GetUpdates())
				require.Equal(t, int64(7), resp.Msg.GetLatestSequence())
				require.Equal(t, "0", resp.Header().Get(chat.ChatCompactedThroughHeader), "a chat never compacted reports 0")
			},
		},
	}, svc.GetChatUpdates)
}
