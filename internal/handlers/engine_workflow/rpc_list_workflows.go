package engine_workflow

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// ListWorkflows lists the caller's org's published workflows by name.
func (s *Service) ListWorkflows(
	ctx context.Context,
	req *connect.Request[pb.ListWorkflowsRequest],
) (*connect.Response[pb.ListWorkflowsResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	list, next, err := s.deps.Catalog.List(ctx, userID, orgID, req.Msg.GetPageToken(), int(req.Msg.GetPageSize()))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.ListWorkflowsResponse{NextPageToken: next}
	for _, w := range list {
		out.Workflows = append(out.Workflows, workflowOut(w))
	}
	return connect.NewResponse(out), nil
}
