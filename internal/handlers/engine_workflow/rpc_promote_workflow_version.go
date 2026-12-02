package engine_workflow

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// PromoteWorkflowVersion points a label at a version of a published workflow.
func (s *Service) PromoteWorkflowVersion(
	ctx context.Context,
	req *connect.Request[pb.PromoteWorkflowVersionRequest],
) (*connect.Response[pb.PromoteWorkflowVersionResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	previous, err := s.deps.Catalog.Promote(ctx, userID, orgID, req.Msg.GetName(), int(req.Msg.GetVersion()), req.Msg.GetLabel())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	detail, err := s.deps.Catalog.Get(ctx, userID, orgID, fmt.Sprintf("%s@v%d", req.Msg.GetName(), req.Msg.GetVersion()))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.PromoteWorkflowVersionResponse{
		Version:         versionOut(detail.Version, detail.Labels),
		PreviousVersion: int32(previous),
	}), nil
}
