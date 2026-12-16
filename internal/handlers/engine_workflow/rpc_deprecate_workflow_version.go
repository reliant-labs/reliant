package engine_workflow

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// DeprecateWorkflowVersion deprecates a version of a published workflow.
func (s *Service) DeprecateWorkflowVersion(
	ctx context.Context,
	req *connect.Request[pb.DeprecateWorkflowVersionRequest],
) (*connect.Response[pb.DeprecateWorkflowVersionResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	v, err := s.deps.Catalog.Deprecate(ctx, userID, orgID, req.Msg.GetName(), int(req.Msg.GetVersion()), req.Msg.GetReason())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	detail, err := s.deps.Catalog.Get(ctx, userID, orgID, fmt.Sprintf("%s@v%d", v.Name, v.Version))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.DeprecateWorkflowVersionResponse{Version: versionOut(v, detail.Labels)}), nil
}
