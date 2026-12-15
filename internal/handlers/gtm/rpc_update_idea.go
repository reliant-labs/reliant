package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateIdea is deprecated: ideas are folded into strategies. It answers
// Unimplemented to a caller GTM admits (ideasRemoved). The gtm_ideas
// cleanup PR removes it (a breaking change that needs approval) or keeps it
// as a stub.
func (s *Service) UpdateIdea(
	ctx context.Context,
	req *connect.Request[pb.UpdateIdeaRequest],
) (*connect.Response[pb.UpdateIdeaResponse], error) {
	return nil, s.ideasRemoved(ctx, req.Msg.GetOrgId(), req.Msg)
}
