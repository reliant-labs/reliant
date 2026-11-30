package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListWorkflowTemplates lists the org's workflow templates.
func (s *Service) ListWorkflowTemplates(
	ctx context.Context,
	req *connect.Request[pb.ListWorkflowTemplatesRequest],
) (*connect.Response[pb.ListWorkflowTemplatesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	var in gtmsvc.ListWorkflowTemplatesInput
	if p := optEnumIn[gtmsvc.WorkflowPurpose](m.Purpose); p != nil {
		in.Purpose = *p
	}
	res, err := s.deps.Service.ListWorkflowTemplates(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListWorkflowTemplatesResponse{Templates: workflowTemplatesOut(res.Templates)}), nil
}
