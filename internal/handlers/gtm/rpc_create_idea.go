package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CreateIdea is deprecated: ideas are folded into strategies. It answers
// Unimplemented to a caller GTM admits (ideasRemoved). The gtm_ideas
// cleanup PR removes it (a breaking change that needs approval) or keeps it
// as a stub.
func (s *Service) CreateIdea(
	ctx context.Context,
	req *connect.Request[pb.CreateIdeaRequest],
) (*connect.Response[pb.CreateIdeaResponse], error) {
	return nil, s.ideasRemoved(ctx, req.Msg.GetOrgId(), req.Msg)
}
