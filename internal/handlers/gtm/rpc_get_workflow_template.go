package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetWorkflowTemplate returns one workflow template by key.
func (s *Service) GetWorkflowTemplate(
	ctx context.Context,
	req *connect.Request[pb.GetWorkflowTemplateRequest],
) (*connect.Response[pb.GetWorkflowTemplateResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	t, err := s.deps.Service.GetWorkflowTemplate(ctx, a, gtmsvc.GetWorkflowTemplateInput{Key: m.GetKey()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetWorkflowTemplateResponse{Template: workflowTemplateOut(t)}), nil
}
