package gtm

import (
	"encoding/json"
	"strings"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// adCallOut is a call as its card shows it: the arguments as indented JSON.
func adCallOut(c gtmsvc.AdCall) *pb.GtmAdCall {
	args := c.Args
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.MarshalIndent(args, "", "  ")
	if err != nil {
		raw = []byte("{}")
	}
	return &pb.GtmAdCall{Action: c.Action, Tool: c.Tool, ArgumentsJson: string(raw)}
}

func adPressOut(p *gtmsvc.AdPress) *pb.GtmAdPress {
	if p == nil {
		return nil
	}
	out := &pb.GtmAdPress{
		Kind: enumOut[pb.GtmAdPressKind](p.Kind, pb.GtmAdPressKind_value), Hash: p.Hash,
		NeedsAdmin: p.NeedsAdmin, Note: p.Note, BlockedReason: p.BlockedReason,
	}
	for _, c := range p.Calls {
		out.Calls = append(out.Calls, adCallOut(c))
	}
	return out
}

func adOut(a gtmsvc.Ad) *pb.GtmAd {
	out := &pb.GtmAd{
		Id: a.ID, ItemId: a.ItemID, CampaignId: a.CampaignID,
		Platform: enumOut[pb.GtmAdPlatform](a.Platform, pb.GtmAdPlatform_value), AccountId: a.AccountID,
		ConnectionId: a.ConnectionID, Create: adCallOut(a.Create), Currency: a.Currency,
		DailyCapMinor: a.DailyCapMinor, LifetimeCapMinor: a.LifetimeCapMinor, StartsOn: a.StartsOn, EndsOn: a.EndsOn,
		FinalUrl: a.FinalURL, Status: enumOut[pb.GtmAdStatus](a.Status, pb.GtmAdStatus_value),
		PlatformCampaignId: a.PlatformCampaignID, Revision: a.Revision, NextPress: adPressOut(a.NextPress),
		AutoPauseArmed: a.AutoPauseArmed, LastError: a.LastError, CreatedBy: a.CreatedBy, CreatedAt: timeOut(a.CreatedAt),
		ActivatedBy: a.ActivatedBy, ActivatedAt: optTimeOut(a.ActivatedAt), UpdatedAt: timeOut(a.UpdatedAt),
		Spend: &pb.GtmAdSpend{
			SpendMinor: a.Spend.SpendMinor, Impressions: a.Spend.Impressions, Clicks: a.Spend.Clicks,
			PlatformConversions: a.Spend.PlatformConversions, FirstDay: a.Spend.FirstDay, LastDay: a.Spend.LastDay,
			FetchedAt: optTimeOut(a.Spend.FetchedAt),
		},
	}
	if a.Budget != nil {
		out.Budget = adCallOut(*a.Budget)
	}
	return out
}

func adCapsOut(c *gtmsvc.AdCaps) *pb.GtmAdCaps {
	if c == nil {
		return nil
	}
	return &pb.GtmAdCaps{Currency: c.Currency, MaxDailyMinor: c.MaxDailyMinor, MaxLifetimeMinor: c.MaxLifetimeMinor,
		UpdatedBy: c.UpdatedBy, UpdatedAt: timeOut(c.UpdatedAt)}
}

// jsonObjectIn parses a request's JSON object field; "" is nil.
func jsonObjectIn(field, raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return nil, &gtmsvc.ValidationError{Field: field, Reason: "must be a JSON object"}
	}
	return m, nil
}
