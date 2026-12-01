// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// AddContactsToCampaign adds contacts to a campaign, NEW.
func (s *Service) AddContactsToCampaign(ctx context.Context, req *connect.Request[pb.AddContactsToCampaignRequest]) (*connect.Response[pb.AddContactsToCampaignResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.AddContactsToCampaign(ctx, a, gtmsvc.AddContactsToCampaignInput{CampaignID: m.GetCampaignId(), ContactIDs: m.GetContactIds()})
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmCampaignContact, 0, len(res.Added))
	for _, c := range res.Added {
		out = append(out, campaignContactOut(c))
	}
	return connect.NewResponse(&pb.AddContactsToCampaignResponse{Added: out, AlreadyInCampaign: count32(res.AlreadyInCampaign)}), nil
}
