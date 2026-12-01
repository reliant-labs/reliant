// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// CreateAutoRule adds a rule.
func (s *Service) CreateAutoRule(ctx context.Context, req *connect.Request[pb.CreateAutoRuleRequest]) (*connect.Response[pb.CreateAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	r, err := s.deps.Service.CreateAutoRule(ctx, a, gtmsvc.CreateAutoRuleInput{
		Kind:     enumIn[gtmsvc.AutoRuleKind](m.GetKind()),
		Settings: autoRuleSettingsIn(m.GetSettings()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateAutoRuleResponse{Rule: autoRuleOut(r)}), nil
}
