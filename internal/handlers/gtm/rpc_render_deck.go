package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// RenderDeck renders DECK markdown as an HTML slide deck; it stores nothing.
func (s *Service) RenderDeck(
	ctx context.Context,
	req *connect.Request[pb.RenderDeckRequest],
) (*connect.Response[pb.RenderDeckResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	out, err := s.deps.Service.RenderDeck(ctx, a, gtmsvc.RenderDeckInput{Title: m.GetTitle(), BodyMD: m.GetBodyMd(), OmitNotes: m.GetOmitNotes()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RenderDeckResponse{Html: out.HTML, SlideCount: int32(out.Slides), RenderVersion: out.RenderVersion}), nil
}
