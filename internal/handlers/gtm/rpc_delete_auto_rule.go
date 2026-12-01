// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// DeleteAutoRule removes a rule.
func (s *Service) DeleteAutoRule(ctx context.Context, req *connect.Request[pb.DeleteAutoRuleRequest]) (*connect.Response[pb.DeleteAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.DeleteAutoRule(ctx, a, gtmsvc.DeleteAutoRuleInput{ID: m.GetId()}); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteAutoRuleResponse{}), nil
}
