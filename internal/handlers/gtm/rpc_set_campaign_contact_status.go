// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SetCampaignContactStatus sets a contact's status in a campaign; an agent
// sets RESEARCHED or NOT_A_FIT (with a reason) only.
func (s *Service) SetCampaignContactStatus(ctx context.Context, req *connect.Request[pb.SetCampaignContactStatusRequest]) (*connect.Response[pb.SetCampaignContactStatusResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	c, err := s.deps.Service.SetCampaignContactStatus(ctx, a, gtmsvc.SetCampaignContactStatusInput{
		CampaignID: m.GetCampaignId(), ContactID: m.GetContactId(), ExpectedRevision: m.GetExpectedRevision(),
		Status: enumIn[gtmsvc.ProspectStatus](m.GetStatus()), Reason: m.GetReason(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetCampaignContactStatusResponse{CampaignContact: campaignContactOut(c)}), nil
}
