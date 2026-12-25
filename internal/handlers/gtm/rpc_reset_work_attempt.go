// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ResetWorkAttempt clears a subject's row in a workflow's work ledger (a
// person's act).
func (s *Service) ResetWorkAttempt(ctx context.Context, req *connect.Request[pb.ResetWorkAttemptRequest]) (*connect.Response[pb.ResetWorkAttemptResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.ResetWorkAttempt(ctx, a, gtmsvc.ResetWorkAttemptInput{
		WorkflowKey: m.GetWorkflowKey(),
		SubjectKind: gtmsvc.WorkSubjectKind(m.GetSubjectKind().String()),
		SubjectID:   m.GetSubjectId(),
	}); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ResetWorkAttemptResponse{}), nil
}
