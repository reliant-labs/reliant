// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetCampaignAttribution returns what a campaign's tagged links brought,
// joined to its items and the org's channels: aggregates only.
func (s *Service) GetCampaignAttribution(
	ctx context.Context,
	req *connect.Request[pb.GetCampaignAttributionRequest],
) (*connect.Response[pb.GetCampaignAttributionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	from, err := timeIn("from", m.GetFrom())
	if err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	to, err := timeIn("to", m.GetTo())
	if err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	in := gtmsvc.GetCampaignAttributionInput{CampaignID: m.GetCampaignId(), Environment: m.GetEnvironment()}
	if from != nil {
		in.From = *from
	}
	if to != nil {
		in.To = *to
	}
	res, err := s.deps.Service.GetCampaignAttribution(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(attributionOut(res)), nil
}

func attributionOut(r gtmsvc.CampaignAttribution) *pb.GetCampaignAttributionResponse {
	out := &pb.GetCampaignAttributionResponse{
		HiddenGroups: count32(r.HiddenGroups), Truncated: r.Truncated, Caveat: r.Caveat,
		From: timeOut(r.From), To: timeOut(r.To), Environment: r.Environment, NotTagged: r.NotTagged,
	}
	for _, row := range r.Rows {
		out.Rows = append(out.Rows, &pb.GtmAttributionRow{
			UtmCampaign: row.UTMCampaign, UtmContent: row.UTMContent, UtmSource: row.UTMSource,
			ItemId: row.ItemID, ItemTitle: row.ItemTitle, ItemFormat: enumOut[pb.GtmItemFormat](row.ItemFormat, pb.GtmItemFormat_value),
			EmailStep: count32(row.EmailStep), ChannelId: row.ChannelID,
			VisitorDays: row.VisitorDays, VisitorDaysHidden: row.VisitorDaysHidden, Signups: row.Signups, SignupsHidden: row.SignupsHidden,
			SpendMinor: row.SpendMinor, Currency: row.Currency,
		})
	}
	for _, ch := range r.Channels {
		out.Channels = append(out.Channels, &pb.GtmAttributionChannel{
			UtmSource: ch.UTMSource, ChannelId: ch.ChannelID, VisitorDays: ch.VisitorDays, Signups: ch.Signups, Partial: ch.Partial,
			SpendMinor: ch.SpendMinor,
		})
	}
	out.SpendMinor, out.SpendCurrency, out.CostPerSignupMinor = r.SpendMinor, r.SpendCurrency, r.CostPerSignupMinor
	for _, a := range r.AdSpend {
		out.AdSpend = append(out.AdSpend, &pb.GtmAttributionAdSpend{
			ItemId: a.ItemID, ItemTitle: a.ItemTitle, Platform: enumOut[pb.GtmAdPlatform](a.Platform, pb.GtmAdPlatform_value),
			SpendMinor: a.SpendMinor, Currency: a.Currency, Impressions: a.Impressions, Clicks: a.Clicks,
		})
	}
	return out
}
