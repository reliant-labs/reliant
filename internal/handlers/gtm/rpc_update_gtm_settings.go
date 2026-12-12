// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateGtmSettings writes the org's GTM settings at the revision read. A
// person's act.
func (s *Service) UpdateGtmSettings(ctx context.Context, req *connect.Request[pb.UpdateGtmSettingsRequest]) (*connect.Response[pb.UpdateGtmSettingsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.UpdateGtmSettings(ctx, a, gtmsvc.UpdateGtmSettingsInput{
		ExpectedRevision: m.GetExpectedRevision(), CRMIncludeBodies: m.GetCrmIncludeBodies(),
		Links: linkSettingsIn(m.GetLinks()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateGtmSettingsResponse{Settings: gtmSettingsOut(set)}), nil
}
