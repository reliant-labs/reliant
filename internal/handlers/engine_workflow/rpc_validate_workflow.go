package engine_workflow

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// ValidateWorkflow runs the publish gate over a bundle without publishing it.
func (s *Service) ValidateWorkflow(
	ctx context.Context,
	req *connect.Request[pb.ValidateWorkflowRequest],
) (*connect.Response[pb.ValidateWorkflowResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	v, err := s.deps.Catalog.Validate(ctx, userID, orgID, req.Msg.GetName(), bundleIn(req.Msg.GetBundle()))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ValidateWorkflowResponse{
		Valid: len(v.Problems) == 0, Problems: v.Problems, Name: v.Name,
		BundleHash: v.BundleHash, RequiresMachine: v.MachineRequirements, SizeBytes: int32(v.SizeBytes),
	}), nil
}
