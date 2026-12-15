// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetApprovalSettings returns the kill switch and every rule.
func (s *Service) GetApprovalSettings(ctx context.Context, req *connect.Request[pb.GetApprovalSettingsRequest]) (*connect.Response[pb.GetApprovalSettingsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.GetApprovalSettings(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(approvalSettingsOut(set)), nil
}
