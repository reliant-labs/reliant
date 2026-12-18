// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/gtm/adspec"
	"github.com/reliant-labs/reliant/internal/store"
)

// The ads-results sync (design §3.5): the ads-results seed workflow runs
// SyncAdResults daily as an invoke_tool node, with no model. For each ad
// with a platform campaign it calls the platform's reporting READ tool for
// the last days (a week by default, to take in late corrections) and stores
// one row per day. It then holds each ACTIVE ad's spend to its caps: at the
// lifetime cap it runs the one pause Activate pre-approved (design D5),
// bound to that exact call by AutoPauseHash; short of it, it reports the
// cap the spend reached (CapAlert), for the workflow to tell a person.

// AdsResultsEndedWindow is how long after an ad ended its results are still
// read.
const AdsResultsEndedWindow = 30 * 24 * time.Hour

// MaxAdResultsDays bounds a sync's window.
const MaxAdResultsDays = 30

// Cap alerts SyncAdResults reports.
const (
	AdCapLifetime80   = "lifetime_80"
	AdCapLifetime100  = "lifetime_100"
	AdCapDailyOverrun = "daily_exceeded"
)

// SyncAdResults implements Service.
func (s *service) SyncAdResults(ctx context.Context, actor Actor, in SyncAdResultsInput) (SyncAdResultsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return SyncAdResultsResult{}, err
	}
	days := in.Days
	if days == 0 {
		days = DefaultAdResultsDays
	}
	if days < 1 || days > MaxAdResultsDays {
		return SyncAdResultsResult{}, invalid("days", "must be 1 to 30")
	}
	if s.ads == nil {
		return SyncAdResultsResult{}, ErrAdsUnavailable
	}
	rows, err := s.store.ListAdSpecsToSync(ctx, actor.OrgID, s.now().Add(-AdsResultsEndedWindow))
	if err != nil {
		return SyncAdResultsResult{}, err
	}
	// Spending ads first, so a sync cut short still held them to their caps.
	sort.SliceStable(rows, func(i, j int) bool { return adSyncRank(rows[i]) < adSyncRank(rows[j]) })
	today := s.today()
	from, to := today.AddDate(0, 0, -days), today.AddDate(0, 0, -1)
	out := SyncAdResultsResult{Ads: make([]AdSyncOutcome, 0, len(rows))}
	for _, row := range rows {
		out.Ads = append(out.Ads, s.syncAd(ctx, actor, row, from, to))
	}
	return out, nil
}

// adSyncRank orders a sync: ads that may be spending (ACTIVE, UPDATING)
// before the rest.
func adSyncRank(row *store.GtmAdSpec) int {
	if st := AdStatus(row.Status); st == AdActive || st == AdUpdating {
		return 0
	}
	return 1
}

// syncAd reads and stores one ad's days, then holds its spend to its caps.
func (s *service) syncAd(ctx context.Context, actor Actor, row *store.GtmAdSpec, from, to time.Time) AdSyncOutcome {
	o := AdSyncOutcome{AdID: row.ID, ItemID: row.ItemID, Platform: AdPlatform(row.Platform), Currency: row.Currency}
	p, ok := AdPlatform(row.Platform).Spec()
	if !ok {
		o.Error = "not an ad platform Reliant supports"
		return o
	}
	action, args := adspec.ResultsCall(p, row.AccountID, row.PlatformCampaignID, from, to)
	res, out := s.callAd(ctx, actor, row, adCall(action, args))
	if out.kind != outcomeOK {
		o.Error = firstNonEmptyStr(out.msg, "no answer")
		return o
	}
	got, err := adspec.ParseResults(p, row.PlatformCampaignID, row.Currency, from, to, adspec.Result{Text: res.Text, Data: res.Data})
	if err != nil {
		o.Error = "could not read " + p.DisplayName() + "'s report: " + clip(err.Error(), 300)
		return o
	}
	now := s.now()
	results := make([]*store.GtmAdResult, 0, len(got))
	for _, d := range got {
		results = append(results, &store.GtmAdResult{
			OrgID: row.OrgID, AdID: row.ID, Day: d.Date, SpendMinor: d.SpendMinor, Currency: row.Currency,
			Impressions: d.Impressions, Clicks: d.Clicks, PlatformConversions: d.Conversions, FetchedAt: now,
		})
		o.SpendMinor += d.SpendMinor
	}
	if err := s.store.UpsertAdResults(ctx, results); err != nil {
		o.Error = "could not store the results"
		s.log.WarnContext(ctx, "gtm: ad results not stored", "ad_id", row.ID, "error", err)
		return o
	}
	o.Days = len(results)
	s.holdToCaps(ctx, actor, row, &o)
	return o
}

// holdToCaps checks an ACTIVE ad's synced spend against its caps.
func (s *service) holdToCaps(ctx context.Context, actor Actor, row *store.GtmAdSpec, o *AdSyncOutcome) {
	if AdStatus(row.Status) != AdActive {
		return
	}
	totals, err := s.store.AdSpendTotals(ctx, row.OrgID, []string{row.ID}, time.Time{}, time.Time{})
	if err != nil {
		s.log.WarnContext(ctx, "gtm: ad spend not summed", "ad_id", row.ID, "error", err)
		return
	}
	spent := totals[row.ID].SpendMinor
	switch {
	case spent >= row.LifetimeCapMinor:
		o.CapAlert = AdCapLifetime100
		o.AutoPaused = s.autoPause(ctx, actor, row)
		return
	case spent*10 >= row.LifetimeCapMinor*8:
		o.CapAlert = AdCapLifetime80
	}
	today := s.today()
	daily, err := s.store.AdDailySpend(ctx, row.OrgID, row.ID, today.AddDate(0, 0, -2), today)
	if err == nil && len(daily) == 2 && daily[0].SpendMinor > row.DailyCapMinor && daily[1].SpendMinor > row.DailyCapMinor && o.CapAlert == "" {
		o.CapAlert = AdCapDailyOverrun
	}
}

// autoPause runs the pause Activate armed, once, when the call it would make
// is exactly the one bound (AutoPauseHash). It reports whether the campaign
// was paused.
func (s *service) autoPause(ctx context.Context, actor Actor, row *store.GtmAdSpec) bool {
	if row.AutoPauseHash == "" || row.AutoPauseUsedAt != nil {
		return false
	}
	p, _ := AdPlatform(row.Platform).Spec()
	action, args := adspec.StatusCall(p, row.AccountID, row.PlatformCampaignID, false)
	if autoPauseHash(row, action, args) != row.AutoPauseHash {
		s.log.WarnContext(ctx, "gtm: an armed ad pause no longer matches its campaign; not run", "ad_id", row.ID)
		return false
	}
	call := adCall(action, args)
	var actionID string
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.store.GetAdSpec(ctx, row.OrgID, row.ID)
		if err != nil {
			return err
		}
		if AdStatus(cur.Status) != AdActive || cur.AutoPauseHash != row.AutoPauseHash || cur.AutoPauseUsedAt != nil {
			return ErrAdNoPress
		}
		now := s.now()
		expected := cur.Revision
		cur.Status, cur.AutoPauseUsedAt, cur.UpdatedBy, cur.UpdatedAt = string(AdUpdating), &now, actor.UserID, now
		if err := s.store.UpdateAdSpec(ctx, cur, expected); err != nil {
			return err
		}
		calls, err := json.Marshal(callsRecord([]AdCall{call}))
		if err != nil {
			return err
		}
		actionID = ulid.Make().String()
		// Decided by the person whose Activate approved it.
		return s.store.InsertAdAction(ctx, &store.GtmAdAction{
			ID: actionID, OrgID: row.OrgID, AdID: row.ID, Kind: string(AdPressPause), Calls: calls,
			ArgsHash: row.AutoPauseHash, DecidedBy: firstNonEmptyStr(cur.ActivatedBy, actor.UserID), Auto: true, DecidedAt: now,
		})
	})
	if err != nil {
		s.log.WarnContext(ctx, "gtm: an armed ad pause was not started", "ad_id", row.ID, "error", err)
		return false
	}
	if err := s.pauseCampaign(ctx, actor, row, actionID, call, AdActive); err != nil {
		s.log.WarnContext(ctx, "gtm: an armed ad pause did not go through", "ad_id", row.ID, "error", err)
		return false
	}
	return true
}

// AttributionAdSpend is one AD item's spend over a results window.
type AttributionAdSpend struct {
	ItemID      string
	ItemTitle   string
	Platform    AdPlatform
	SpendMinor  int64
	Currency    string
	Impressions int64
	Clicks      int64
}

// AdSpendCaveat is added to a results caveat when the campaign has ad
// spend.
const AdSpendCaveat = " Spend is the platform's; signups are visitors who allowed analytics."

// addAdSpend puts the campaign's ads' spend over [from, to) on out: each ad,
// each row and channel of an ad item, the total, and the cost per signup.
func (s *service) addAdSpend(ctx context.Context, orgID, campaignID string, from, to time.Time, out *CampaignAttribution) error {
	rows, err := s.store.ListAdSpecs(ctx, orgID, &campaignID, nil, MaxAdsPerSync)
	if err != nil || len(rows) == 0 {
		return err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	toDay := day(to.UTC())
	if !to.UTC().Equal(toDay) {
		toDay = toDay.AddDate(0, 0, 1)
	}
	totals, err := s.store.AdSpendTotals(ctx, orgID, ids, day(from.UTC()), toDay)
	if err != nil {
		return err
	}
	byItem := map[string]AttributionAdSpend{}
	currencies := map[string]bool{}
	for _, r := range rows {
		t, ok := totals[r.ID]
		if !ok {
			continue
		}
		a := AttributionAdSpend{ItemID: r.ItemID, Platform: AdPlatform(r.Platform), SpendMinor: t.SpendMinor,
			Currency: r.Currency, Impressions: t.Impressions, Clicks: t.Clicks}
		if item, err := s.store.GetItem(ctx, orgID, r.ItemID); err == nil {
			a.ItemTitle = item.Title
		}
		byItem[r.ItemID] = a
		out.AdSpend = append(out.AdSpend, a)
		currencies[r.Currency] = true
		out.SpendMinor += t.SpendMinor
	}
	if len(out.AdSpend) == 0 {
		return nil
	}
	sort.SliceStable(out.AdSpend, func(i, j int) bool { return out.AdSpend[i].SpendMinor > out.AdSpend[j].SpendMinor })
	if len(currencies) != 1 {
		out.SpendMinor = 0
		return nil
	}
	for c := range currencies {
		out.SpendCurrency = c
	}
	out.Caveat += AdSpendCaveat
	bySource := map[string]int64{}
	var signups int64
	// Hidden groups and a cut list leave signups out of the rows: no cost
	// per signup on an incomplete count.
	withheld := out.HiddenGroups > 0 || out.Truncated
	for i := range out.Rows {
		r := &out.Rows[i]
		signups += r.Signups
		withheld = withheld || r.SignupsHidden
		if a, ok := byItem[r.ItemID]; ok && r.ItemID != "" {
			// One item's spend on its first row only: a post's links can
			// carry several sources, and spend is the ad's, not a link's.
			r.SpendMinor, r.Currency = a.SpendMinor, a.Currency
			bySource[r.UTMSource] += a.SpendMinor
			delete(byItem, r.ItemID)
		}
	}
	for i := range out.Channels {
		out.Channels[i].SpendMinor = bySource[out.Channels[i].UTMSource]
	}
	if out.SpendMinor > 0 && signups > 0 && !withheld {
		out.CostPerSignupMinor = (out.SpendMinor + signups - 1) / signups
	}
	return nil
}
