// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateGtmEventPreferences writes the org's event preferences at the
// settings revision read. A person's act.
func (s *Service) UpdateGtmEventPreferences(ctx context.Context, req *connect.Request[pb.UpdateGtmEventPreferencesRequest]) (*connect.Response[pb.UpdateGtmEventPreferencesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.UpdateEventPreferences(ctx, a, gtmsvc.UpdateEventPreferencesInput{
		ExpectedRevision: m.GetExpectedRevision(), Preferences: eventPreferencesIn(m.GetPreferences()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateGtmEventPreferencesResponse{Settings: gtmSettingsOut(set)}), nil
}
