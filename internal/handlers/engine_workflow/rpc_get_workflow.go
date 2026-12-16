package engine_workflow

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// GetWorkflow returns one version of a published workflow with its bundle:
// the version named, the one a label points at, or the one a bare name runs.
func (s *Service) GetWorkflow(
	ctx context.Context,
	req *connect.Request[pb.GetWorkflowRequest],
) (*connect.Response[pb.GetWorkflowResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	ref := req.Msg.GetName()
	switch sel := req.Msg.GetSelector().(type) {
	case *pb.GetWorkflowRequest_Version:
		ref = fmt.Sprintf("%s@v%d", ref, sel.Version)
	case *pb.GetWorkflowRequest_Label:
		ref = ref + "@" + sel.Label
	}
	detail, err := s.deps.Catalog.Get(ctx, userID, orgID, ref)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetWorkflowResponse{
		Version:       versionOut(detail.Version, detail.Labels),
		Bundle:        bundleOut(detail.Bundle),
		LatestVersion: int32(detail.LatestVersion),
	}), nil
}
