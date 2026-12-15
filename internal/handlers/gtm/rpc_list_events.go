// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListEvents lists the org's events by first day, then name.
func (s *Service) ListEvents(ctx context.Context, req *connect.Request[pb.ListEventsRequest]) (*connect.Response[pb.ListEventsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.ListEventsInput{
		Statuses:   enumsIn[gtmsvc.EventStatus](m.GetStatuses()),
		CampaignID: m.CampaignId,
		Placement:  enumIn[gtmsvc.EventPlacement](m.GetPlacement()),
		PageSize:   int(m.GetPageSize()),
		PageToken:  m.GetPageToken(),
	}
	if in.From, err = dateIn("from", m.GetFrom()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if in.To, err = dateIn("to", m.GetTo()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if in.CFPBefore, err = dateIn("cfp_before", m.GetCfpBefore()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	res, err := s.deps.Service.ListEvents(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmEvent, 0, len(res.Events))
	for _, e := range res.Events {
		out = append(out, eventOut(e))
	}
	return connect.NewResponse(&pb.ListEventsResponse{Events: out, NextPageToken: res.NextPageToken}), nil
}
