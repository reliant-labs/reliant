// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateAutoRule replaces a rule's settings.
func (s *Service) UpdateAutoRule(ctx context.Context, req *connect.Request[pb.UpdateAutoRuleRequest]) (*connect.Response[pb.UpdateAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	r, err := s.deps.Service.UpdateAutoRule(ctx, a, gtmsvc.UpdateAutoRuleInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Settings: autoRuleSettingsIn(m.GetSettings()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateAutoRuleResponse{Rule: autoRuleOut(r)}), nil
}
