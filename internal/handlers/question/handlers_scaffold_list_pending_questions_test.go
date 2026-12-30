package question_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	question "github.com/reliant-labs/reliant/internal/handlers/question"
)

// TestListPendingQuestionsRejectsUnknownChat (question_pending_lookup_test.go)
// covers the lookup against a real database; these rows need none.
func TestListPendingQuestions_Generated(t *testing.T) {
	t.Parallel()

	// No question or chat exists (emptyQuestionRepo).
	svc := question.NewTestQuestion(t, question.WithQuestionDeps(question.Deps{Attendance: &question.MockChatAttendance{}, Writer: &question.MockMessageWriter{}, Mailbox: &question.MockMailbox{}, Repo: emptyQuestionRepo(), ChatRows: emptyChatRows(), ChatViews: emptyChatViews()}))

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListPendingQuestionsRequest, pb.ListPendingQuestionsResponse]{
		{
			Name:    "a set but empty chat_id is invalid",
			Req:     connect.NewRequest(&pb.ListPendingQuestionsRequest{ChatId: proto.String("")}),
			Ctx:     question.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "unknown chat is not found",
			Req:     connect.NewRequest(&pb.ListPendingQuestionsRequest{ChatId: proto.String("chat-1")}),
			Ctx:     question.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
	}, svc.ListPendingQuestions)
}
