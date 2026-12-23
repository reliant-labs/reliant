package light_tool

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// ListLightTools lists the tools the caller's chat can use now, in the order
// to offer them, with the instructions that go with them.
func (s *Service) ListLightTools(
	ctx context.Context,
	req *connect.Request[pb.ListLightToolsRequest],
) (*connect.Response[pb.ListLightToolsResponse], error) {
	sc, err := s.openScope(ctx, auth.MustGetUserID(ctx), req.Msg.GetChatId())
	if err != nil {
		return nil, err
	}
	offered := s.offers(ctx, sc)
	noMemory := s.excludesMemory(ctx, sc)
	out := &pb.ListLightToolsResponse{Instructions: instructionsFor(offered, sc.shared), UntrustedNotice: untrustedNotice, SeenByOthers: sc.shared}
	for _, t := range catalog {
		if offered[t.app] && (!t.memory || !noMemory) && (!t.personal() || !sc.shared) {
			out.Tools = append(out.Tools, t.proto(sc))
		}
	}
	return connect.NewResponse(out), nil
}
