package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListPositioningRevisions lists the positioning's recorded revisions,
// newest first, each whole with who wrote it.
func (s *Service) ListPositioningRevisions(
	ctx context.Context,
	req *connect.Request[pb.ListPositioningRevisionsRequest],
) (*connect.Response[pb.ListPositioningRevisionsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListPositioningRevisions(ctx, a, gtmsvc.ListPositioningRevisionsInput{
		PageSize:  int(m.GetPageSize()),
		PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListPositioningRevisionsResponse{
		Revisions:     make([]*pb.GtmPositioningRevision, 0, len(res.Revisions)),
		NextPageToken: res.NextPageToken,
	}
	for _, r := range res.Revisions {
		out.Revisions = append(out.Revisions, positioningRevisionOut(a.OrgID, r))
	}
	return connect.NewResponse(out), nil
}
