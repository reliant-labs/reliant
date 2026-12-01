package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertWorkflowTemplate creates or changes a workflow template: a person's
// act (the domain refuses an agent).
func (s *Service) UpsertWorkflowTemplate(
	ctx context.Context,
	req *connect.Request[pb.UpsertWorkflowTemplateRequest],
) (*connect.Response[pb.UpsertWorkflowTemplateResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpsertWorkflowTemplate(ctx, a, gtmsvc.UpsertWorkflowTemplateInput{
		ID:                   m.GetId(),
		ExpectedRevision:     m.GetExpectedRevision(),
		Key:                  m.GetKey(),
		Name:                 m.Name,
		Purpose:              optEnumIn[gtmsvc.WorkflowPurpose](m.Purpose),
		DescriptionMD:        m.DescriptionMd,
		Definition:           m.Definition,
		NeedsMCP:             m.NeedsMcp,
		NeedsMachine:         m.NeedsMachine,
		DefaultMachinePoolID: m.DefaultMachinePoolId,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertWorkflowTemplateResponse{
		Template: workflowTemplateOut(res.Template),
		Created:  res.Created,
	}), nil
}
