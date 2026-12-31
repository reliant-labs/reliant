package chat_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	chat "github.com/reliant-labs/reliant/internal/handlers/chat"
)

// TestListChatPullRequests_Generated runs the request-shape rows for
// ListChatPullRequests; what it answers is TestListChatPullRequests.
func TestListChatPullRequests_Generated(t *testing.T) {
	t.Parallel()

	svc := chat.NewTestChat(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListChatPullRequestsRequest, pb.ListChatPullRequestsResponse]{
		{
			Name:    "missing_chat_id",
			Req:     connect.NewRequest(&pb.ListChatPullRequestsRequest{}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.ListChatPullRequests)
}
