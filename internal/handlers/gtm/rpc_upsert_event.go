// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertEvent creates an event or replaces one at the revision read.
func (s *Service) UpsertEvent(ctx context.Context, req *connect.Request[pb.UpsertEventRequest]) (*connect.Response[pb.UpsertEventResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	f := gtmsvc.EventFields{
		Name: m.GetName(), Online: m.GetOnline(), City: m.GetCity(), Country: m.GetCountry(), Venue: m.GetVenue(),
		Latitude: m.Latitude, Longitude: m.Longitude, URL: m.GetUrl(), CostMinor: m.CostMinor, Currency: m.GetCurrency(),
		CostNote: m.GetCostNote(), Placement: enumIn[gtmsvc.EventPlacement](m.GetPlacement()), PlacementReason: m.GetPlacementReason(),
		AudienceFit: optFloat64(m.AudienceFit), FitReason: m.GetFitReason(), SizeNote: m.GetSizeNote(), CFPURL: m.GetCfpUrl(),
		CampaignID: m.GetCampaignId(), NotesMD: m.GetNotesMd(),
	}
	starts, err := dateIn("starts_on", m.GetStartsOn())
	if err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if starts != nil {
		f.StartsOn = *starts
	}
	if f.EndsOn, err = dateIn("ends_on", m.GetEndsOn()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if f.CFPDeadline, err = dateIn("cfp_deadline", m.GetCfpDeadline()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if f.StartsAt, err = timeIn("starts_at", m.GetStartsAt()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	if f.EndsAt, err = timeIn("ends_at", m.GetEndsAt()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	res, err := s.deps.Service.UpsertEvent(ctx, a, gtmsvc.UpsertEventInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), EventFields: f,
		Status: enumIn[gtmsvc.EventStatus](m.GetStatus()), SourceKind: sourceKindIn(m.GetSourceKind()), SourceRef: m.GetSourceRef(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertEventResponse{Event: eventOut(res.Event), Created: res.Created}), nil
}
