package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListGtmWorkflows lists the org's GTM workflows the caller may see.
func (s *Service) ListGtmWorkflows(
	ctx context.Context,
	req *connect.Request[pb.ListGtmWorkflowsRequest],
) (*connect.Response[pb.ListGtmWorkflowsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListWorkflows(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListGtmWorkflowsResponse{Truncated: res.Truncated}
	for _, w := range res.Workflows {
		out.Workflows = append(out.Workflows, workflowOut(w))
	}
	return connect.NewResponse(out), nil
}
