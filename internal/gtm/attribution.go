// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A campaign's results (research/gtm/phase4/design-utm-attribution.md, §7):
// the campaign_attribution analytics template, read for the campaign and
// joined to its items and the org's channels, for the campaign page's
// Results panel. Aggregates only; a count under MinAttributionGroup is
// withheld, never shown as a smaller number.

// AttributionCaveat is the line every result carries: what the numbers
// cannot say.
const AttributionCaveat = "Visitors who allowed analytics, on links GTM tagged: a floor, not a census. A link a reader stripped or a platform rewrote counts nowhere."

// DefaultAttributionWindow is the window a results read with no From covers.
const DefaultAttributionWindow = MaxSQLAnalyticsWindow

// GetCampaignAttributionInput is the input to Service.GetCampaignAttribution.
type GetCampaignAttributionInput struct {
	CampaignID string
	// From and To bound the window, half-open; zero To is now, zero From is
	// DefaultAttributionWindow before To. At most 30 days.
	From time.Time
	To   time.Time
	// Environment names the deploy environment to read ("prod"); "" reads
	// every environment.
	Environment string
}

// AttributionRow is one (utm_campaign, utm_content, utm_source) group of a
// campaign's results, joined to what it names.
type AttributionRow struct {
	UTMCampaign string
	UTMContent  string
	UTMSource   string
	// ItemID, ItemTitle and ItemFormat are the post utm_content names; ""
	// for an email's step, OtherContent or none.
	ItemID     string
	ItemTitle  string
	ItemFormat ItemFormat
	// EmailStep is an email's step (step-<n>); 0 otherwise.
	EmailStep int
	// ChannelID is the org's channel whose utm_source this is; "" for none.
	ChannelID string
	// VisitorDays and Signups are 0 when withheld (the Hidden flags).
	VisitorDays       int64
	VisitorDaysHidden bool
	Signups           int64
	SignupsHidden     bool
	// SpendMinor and Currency are an AD item's synced spend over the
	// window (ads_results.go); 0 and "" for any other row.
	SpendMinor int64
	Currency   string
}

// AttributionChannel is a campaign's results summed per utm_source, over
// the counts shown: Partial says some of its groups' counts were withheld,
// so its sums leave them out.
type AttributionChannel struct {
	UTMSource   string
	ChannelID   string
	VisitorDays int64
	Signups     int64
	Partial     bool
	// SpendMinor is its rows' spend.
	SpendMinor int64
}

// CampaignAttribution is a campaign's results.
type CampaignAttribution struct {
	CampaignID string
	From       time.Time
	To         time.Time
	// Environment is the environment read; "" is every environment.
	Environment string
	// NotTagged is a campaign none of whose links has been tagged: it has
	// no utm_campaign key, and nothing was read.
	NotTagged bool
	Rows      []AttributionRow
	Channels  []AttributionChannel
	// HiddenGroups counts the groups hidden and the counts withheld.
	HiddenGroups int
	Truncated    bool
	Caveat       string
	// SpendMinor and SpendCurrency are the campaign's ads' spend over the
	// window; 0 and "" with none, or in more than one currency.
	SpendMinor    int64
	SpendCurrency string
	// CostPerSignupMinor is SpendMinor over the signups shown, rounded up;
	// 0 when there is no spend or signup, or a signup count was withheld.
	CostPerSignupMinor int64
	// AdSpend is each AD item's spend over the window.
	AdSpend []AttributionAdSpend
}

// GetCampaignAttribution reads what the campaign's tagged links brought.
func (s *service) GetCampaignAttribution(ctx context.Context, actor Actor, in GetCampaignAttributionInput) (CampaignAttribution, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignAttribution{}, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return CampaignAttribution{}, err
	}
	if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
		return CampaignAttribution{}, s.notFound(ctx, err, "campaign", in.CampaignID)
	}
	to := in.To
	if to.IsZero() {
		to = s.now()
	}
	from := in.From
	if from.IsZero() {
		from = to.Add(-DefaultAttributionWindow)
	}
	out := CampaignAttribution{CampaignID: in.CampaignID, From: from.UTC(), To: to.UTC(), Environment: in.Environment, Caveat: AttributionCaveat,
		Rows: []AttributionRow{}, Channels: []AttributionChannel{}}
	keys, err := s.store.ListCampaignUTMKeys(ctx, actor.OrgID, in.CampaignID)
	if err != nil {
		return CampaignAttribution{}, err
	}
	if len(keys) == 0 {
		out.NotTagged = true
		if err := s.addAdSpend(ctx, actor.OrgID, in.CampaignID, from, to, &out); err != nil {
			return CampaignAttribution{}, err
		}
		return out, nil
	}
	res, err := s.ReadProductAnalytics(ctx, actor, AnalyticsQuery{
		Template: AnalyticsCampaignAttribution, CampaignID: in.CampaignID, From: from, To: to, Environment: in.Environment, Limit: MaxAnalyticsRows,
	})
	if err != nil {
		return CampaignAttribution{}, err
	}
	out.From, out.To, out.HiddenGroups, out.Truncated = res.From, res.To, res.HiddenGroups, res.Truncated
	items, err := s.store.ListItems(ctx, ItemFilter{OrgID: actor.OrgID, CampaignID: &in.CampaignID, Limit: MaxAttributionContents})
	if err != nil {
		return CampaignAttribution{}, err
	}
	byID := make(map[string]Item, len(items))
	for _, r := range items {
		byID[r.ID] = itemFromRow(r)
	}
	sources, err := s.channelsBySource(ctx, actor.OrgID)
	if err != nil {
		return CampaignAttribution{}, err
	}
	channels := map[string]*AttributionChannel{}
	var order []string
	for _, r := range res.Rows {
		row := AttributionRow{
			UTMCampaign: r.Campaign, UTMContent: r.Content, UTMSource: r.Source, ChannelID: sources[r.Source],
			VisitorDays: r.Visitors, VisitorDaysHidden: r.Hidden.Has(HiddenVisitors),
			Signups: r.Signups, SignupsHidden: r.Hidden.Has(HiddenSignups),
		}
		if it, ok := byID[r.Content]; ok {
			row.ItemID, row.ItemTitle, row.ItemFormat = it.ID, it.Title, it.Format
		} else if n, ok := strings.CutPrefix(r.Content, "step-"); ok {
			row.EmailStep, _ = strconv.Atoi(n)
		}
		out.Rows = append(out.Rows, row)
		ch, ok := channels[r.Source]
		if !ok {
			ch = &AttributionChannel{UTMSource: r.Source, ChannelID: row.ChannelID}
			channels[r.Source] = ch
			order = append(order, r.Source)
		}
		ch.VisitorDays += row.VisitorDays
		ch.Signups += row.Signups
		ch.Partial = ch.Partial || row.VisitorDaysHidden || row.SignupsHidden
	}
	for _, src := range order {
		out.Channels = append(out.Channels, *channels[src])
	}
	sort.SliceStable(out.Channels, func(i, j int) bool {
		a, b := out.Channels[i], out.Channels[j]
		if a.VisitorDays != b.VisitorDays {
			return a.VisitorDays > b.VisitorDays
		}
		return a.UTMSource < b.UTMSource
	})
	if err := s.addAdSpend(ctx, actor.OrgID, in.CampaignID, out.From, out.To, &out); err != nil {
		return CampaignAttribution{}, err
	}
	return out, nil
}

// channelsBySource maps a utm_source, as tagging writes it (the channel's
// override, else its key, lower-cased), to the org's channel.
func (s *service) channelsBySource(ctx context.Context, orgID string) (map[string]string, error) {
	rows, err := s.store.ListChannels(ctx, ChannelFilter{OrgID: orgID, Limit: MaxChannels})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		src := r.UtmSource
		if src == "" {
			src = r.Key
		}
		out[strings.ToLower(src)] = r.ID
	}
	return out, nil
}
