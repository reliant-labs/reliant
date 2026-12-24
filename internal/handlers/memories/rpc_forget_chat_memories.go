package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// ForgetChatMemories retires what was learned in one chat
// (memory.Service.ForgetChat). It is acting in the chat, so only its owner or
// a member who may reply asks it (a viewer is answered as an outsider), and
// only as a person.
func (s *Service) ForgetChatMemories(
	ctx context.Context,
	req *connect.Request[pb.ForgetChatMemoriesRequest],
) (*connect.Response[pb.ForgetChatMemoriesResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	chatID := req.Msg.GetChatId()
	if chatID == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if err := s.actsInChat(ctx, c, chatID, ""); err != nil {
		return nil, err
	}
	if err := requirePerson(ctx, "forget a chat's memory"); err != nil {
		return nil, err
	}
	res, err := s.deps.Memory.ForgetChat(ctx, memory.ForgetChatRequest{ActorUserID: c.userID, ChatID: chatID, ByPerson: c.person})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ForgetChatMemoriesResponse{RetiredIds: res.Retired, Kept: int32(res.Kept)}), nil
}
