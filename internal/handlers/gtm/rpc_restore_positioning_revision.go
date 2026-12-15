package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// RestorePositioningRevision writes a recorded revision back as a new one,
// as the caller: a person's act. A stale expected_revision is Aborted.
func (s *Service) RestorePositioningRevision(
	ctx context.Context,
	req *connect.Request[pb.RestorePositioningRevisionRequest],
) (*connect.Response[pb.RestorePositioningRevisionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	p, err := s.deps.Service.RestorePositioningRevision(ctx, a, gtmsvc.RestorePositioningRevisionInput{
		Revision:         m.GetRevision(),
		ExpectedRevision: m.GetExpectedRevision(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RestorePositioningRevisionResponse{Positioning: positioningOut(p)}), nil
}
