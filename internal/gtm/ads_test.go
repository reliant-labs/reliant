// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// fakeAdCalls answers Cogny calls by action, and records each.
type fakeAdCalls struct {
	calls   []AdCallInput
	answers map[string]func(in AdCallInput) (AdCallResult, error)
}

func (c *fakeAdCalls) Call(_ context.Context, _ Actor, in AdCallInput) (AdCallResult, error) {
	c.calls = append(c.calls, in)
	if f, ok := c.answers[in.Action]; ok {
		return f(in)
	}
	return AdCallResult{}, fmt.Errorf("%w: no answer for %s", ErrAdCallNotMade, in.Action)
}

func (c *fakeAdCalls) called(action string) []AdCallInput {
	var out []AdCallInput
	for _, in := range c.calls {
		if in.Action == action {
			out = append(out, in)
		}
	}
	return out
}

type fakeAdmins struct{ admins map[string]bool }

func (a fakeAdmins) RequireAdmin(_ context.Context, userID, _, action string) error {
	if a.admins[userID] {
		return nil
	}
	return personOnlyAdmin(action)
}

const (
	metaCreate = "cogny/meta_ads_create_campaign@1"
	metaStatus = "cogny/meta_ads_update_campaign_status@1"
	metaRead   = "cogny/meta_ads_get_campaigns@1"
	metaReport = "cogny/meta_ads_get_insights@1"
)

// adsFixture is newFixture's with ads: a Meta account whose campaign c-1
// reads back as metaStatus says.
func adsFixture(t *testing.T) (*fixture, *fakeAdCalls, *string) {
	t.Helper()
	f := newFixture(t)
	status := "PAUSED"
	calls := &fakeAdCalls{answers: map[string]func(AdCallInput) (AdCallResult, error){
		metaCreate: func(AdCallInput) (AdCallResult, error) { return AdCallResult{Text: `{"id":"c-1"}`}, nil },
		metaRead: func(AdCallInput) (AdCallResult, error) {
			return AdCallResult{Text: fmt.Sprintf(`[{"id":"c-1","status":%q,"lifetime_budget":"5000","currency":"USD"}]`, status)}, nil
		},
		metaStatus: func(in AdCallInput) (AdCallResult, error) {
			status, _ = in.Args["status"].(string)
			return AdCallResult{Text: `{"success":true}`}, nil
		},
	}}
	f.svc = New(Deps{
		Store: f.store, Gate: allowGate(orgA, orgB),
		Clock:       &MockClock{NowFunc: func() time.Time { return f.now }},
		Connections: f.conns, Ads: calls, Admins: fakeAdmins{admins: map[string]bool{"u-admin": true}},
	})
	return f, calls, &status
}

var admin = Actor{UserID: "u-admin", OrgID: orgA, Kind: ActorPerson}

func adItem(t *testing.T, f *fixture, status ItemStatus) Item {
	t.Helper()
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatAd, Title: "Launch ad", BodyMD: "Try it", Status: status})
	require.NoError(t, err)
	return it
}

func metaDraft(itemID string) SaveAdDraftInput {
	return SaveAdDraftInput{
		ItemID: itemID, Platform: AdPlatformMetaAds, AccountID: "act_42", ConnectionID: "conn-cogny",
		CreateArgs: map[string]any{"name": "Launch", "objective": "OUTCOME_TRAFFIC", "lifetime_budget": float64(5000), "status": "ACTIVE"},
		Currency:   "USD", DailyCapMinor: 5000, LifetimeCapMinor: 50000,
	}
}

func setCaps(t *testing.T, f *fixture) {
	t.Helper()
	_, err := f.svc.SetAdCaps(ctx(), admin, SetAdCapsInput{Currency: "USD", MaxDailyMinor: 10000, MaxLifetimeMinor: 100000})
	require.NoError(t, err)
}

func TestSaveAdDraft(t *testing.T) {
	t.Run("an agent drafts; the status is forced paused and the card shows the exact call", func(t *testing.T) {
		f, calls, _ := adsFixture(t)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		assert.Equal(t, AdDraft, ad.Status)
		assert.Equal(t, "PAUSED", ad.Create.Args["status"], "whatever the draft said")
		assert.Equal(t, metaCreate, ad.Create.Action)
		require.NotNil(t, ad.NextPress)
		assert.Equal(t, AdPressCreatePaused, ad.NextPress.Kind)
		assert.Equal(t, "PAUSED", ad.NextPress.Calls[0].Args["status"])
		assert.Contains(t, ad.NextPress.BlockedReason, "no ad caps", "no press until the org has caps")
		assert.Empty(t, calls.calls, "a draft calls nothing")
	})

	t.Run("over its daily cap after conversion: refused", func(t *testing.T) {
		f, _, _ := adsFixture(t)
		it := adItem(t, f, ItemDraft)
		in := metaDraft(it.ID)
		in.CreateArgs["lifetime_budget"] = float64(5001)
		_, err := f.svc.SaveAdDraft(ctx(), agent, in)
		var v *ValidationError
		require.ErrorAs(t, err, &v)
	})

	t.Run("not an AD item: refused", func(t *testing.T) {
		f, _, _ := adsFixture(t)
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "x"})
		require.NoError(t, err)
		_, err = f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "item_id", v.Field)
	})
}

func TestAdPresses(t *testing.T) {
	t.Run("create paused, activate, pause: each bound to its hash", func(t *testing.T) {
		f, calls, status := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		require.Empty(t, ad.NextPress.BlockedReason)
		press := AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash}

		_, err = f.svc.CreateAdPaused(ctx(), agent, press)
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po, "an agent never presses")
		_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: strings.Repeat("0", 64)})
		require.ErrorIs(t, err, ErrAdCardStale)
		require.Empty(t, calls.called(metaCreate))

		ad, err = f.svc.CreateAdPaused(ctx(), person, press)
		require.NoError(t, err)
		assert.Equal(t, AdPaused, ad.Status)
		assert.Equal(t, "c-1", ad.PlatformCampaignID)
		assert.Empty(t, ad.LastError)
		sent := calls.called(metaCreate)
		require.Len(t, sent, 1)
		assert.Equal(t, "PAUSED", sent[0].Args["status"])
		assert.Equal(t, "conn-cogny", sent[0].ConnectionID)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, got.Status, "the press approves the ad's content")
		_, err = f.svc.CreateAdPaused(ctx(), person, press)
		require.ErrorIs(t, err, ErrAdNoPress, "a second press creates nothing")

		require.NotNil(t, ad.NextPress)
		require.Equal(t, AdPressActivate, ad.NextPress.Kind)
		assert.True(t, ad.NextPress.NeedsAdmin)
		activate := AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash}
		_, err = f.svc.ActivateAd(ctx(), agent, activate)
		require.ErrorAs(t, err, &po, "agents cannot activate")
		_, err = f.svc.ActivateAd(ctx(), person, activate)
		require.ErrorAs(t, err, &po, "only an owner or admin activates")
		_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: strings.Repeat("0", 64)})
		require.ErrorIs(t, err, ErrAdCardStale)
		require.Empty(t, calls.called(metaStatus))
		ad, err = f.svc.ActivateAd(ctx(), admin, activate)
		require.NoError(t, err)
		assert.Equal(t, AdActive, ad.Status)
		assert.Equal(t, "ACTIVE", *status)
		assert.True(t, ad.AutoPauseArmed)
		assert.Equal(t, "u-admin", ad.ActivatedBy)

		require.Equal(t, AdPressPause, ad.NextPress.Kind)
		ad, err = f.svc.PauseAd(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		assert.Equal(t, AdPaused, ad.Status)
		assert.Equal(t, "PAUSED", *status)
		assert.False(t, ad.AutoPauseArmed, "a pause disarms it; Activate arms it again")

		var kinds []string
		for _, a := range f.store.ads().actions {
			kinds = append(kinds, a.Kind)
			assert.NotNil(t, a.FinishedAt)
		}
		assert.Equal(t, []string{string(AdPressCreatePaused), string(AdPressActivate), string(AdPressPause)}, kinds)
	})

	t.Run("activate refuses a campaign whose read-back is over the caps", func(t *testing.T) {
		f, calls, _ := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		calls.answers[metaRead] = func(AdCallInput) (AdCallResult, error) {
			return AdCallResult{Text: `[{"id":"c-1","status":"PAUSED","lifetime_budget":"60000","currency":"USD"}]`}, nil
		}
		_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		var refused *AdRefusedError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Reason, "above the ad's caps")
		assert.Empty(t, calls.called(metaStatus), "nothing was started")
	})

	// The caps are limits the platform enforces before anything spends:
	// the results sync's pause reports a day late and may be disabled.
	t.Run("activate refuses a read-back whose budget the platform does not hold to the caps", func(t *testing.T) {
		for name, budget := range map[string]string{
			"a daily budget with no lifetime limit":      `"daily_budget":"5000","currency":"USD"`,
			"a lifetime-only budget above the daily cap": `"lifetime_budget":"9000","currency":"USD"`,
			"a daily budget and a zero lifetime budget":  `"daily_budget":"100","lifetime_budget":"0","currency":"USD"`,
			"a budget in another currency":               `"lifetime_budget":"5000","currency":"SEK"`,
			"a budget whose currency is not reported":    `"lifetime_budget":"5000"`,
		} {
			t.Run(name, func(t *testing.T) {
				f, calls, _ := adsFixture(t)
				setCaps(t, f)
				it := adItem(t, f, ItemReview)
				ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
				require.NoError(t, err)
				ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
				require.NoError(t, err)
				calls.answers[metaRead] = func(AdCallInput) (AdCallResult, error) {
					return AdCallResult{Text: `[{"id":"c-1","status":"PAUSED",` + budget + `}]`}, nil
				}
				_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
				var refused *AdRefusedError
				require.ErrorAs(t, err, &refused)
				assert.Contains(t, refused.Reason, "was not started")
				assert.Empty(t, calls.called(metaStatus), "nothing was started")
			})
		}
	})

	t.Run("an answer that does not say whether the campaign was made is not a refusal", func(t *testing.T) {
		f, calls, _ := adsFixture(t)
		setCaps(t, f)
		calls.answers[metaCreate] = func(AdCallInput) (AdCallResult, error) {
			return AdCallResult{IsError: true, Uncertain: true, Text: "Meta failed (HTTP 502)"}, nil
		}
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		var refused *AdRefusedError
		require.ErrorAs(t, err, &refused)
		row := f.store.ads().specs[ad.ID]
		assert.Equal(t, string(AdFailed), row.Status, "never back to a draft another press creates again unwarned")
		assert.Contains(t, row.LastError, "may or may not exist")
	})

	t.Run("a platform refusal leaves the ad a draft", func(t *testing.T) {
		f, calls, _ := adsFixture(t)
		setCaps(t, f)
		calls.answers[metaCreate] = func(AdCallInput) (AdCallResult, error) {
			return AdCallResult{IsError: true, Text: "Invalid objective"}, nil
		}
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		var refused *AdRefusedError
		require.ErrorAs(t, err, &refused)
		row := f.store.ads().specs[ad.ID]
		assert.Equal(t, string(AdDraft), row.Status)
		assert.Contains(t, row.LastError, "Invalid objective")
	})

	t.Run("an org cap lowered after the draft blocks the press", func(t *testing.T) {
		f, _, _ := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		_, err = f.svc.SetAdCaps(ctx(), admin, SetAdCapsInput{Currency: "USD", MaxDailyMinor: 1000, MaxLifetimeMinor: 100000})
		require.NoError(t, err)
		_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		var refused *AdRefusedError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Reason, "daily cap")
	})

	t.Run("caps: an owner or admin's, a person's", func(t *testing.T) {
		f, _, _ := adsFixture(t)
		_, err := f.svc.SetAdCaps(ctx(), person, SetAdCapsInput{Currency: "USD", MaxDailyMinor: 1, MaxLifetimeMinor: 1})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)
		_, err = f.svc.SetAdCaps(ctx(), Actor{UserID: "u-admin", OrgID: orgA, Kind: ActorAgent}, SetAdCapsInput{Currency: "USD"})
		require.ErrorAs(t, err, &po)
	})
}

func TestAdActivationPlatformLimitations(t *testing.T) {
	for _, platform := range []AdPlatform{AdPlatformXAds, AdPlatformMetaAds, AdPlatformRedditAds} {
		t.Run(string(platform), func(t *testing.T) {
			f, calls, _ := adsFixture(t)
			setCaps(t, f)
			it := adItem(t, f, ItemReview)
			ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
			require.NoError(t, err)
			ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
			require.NoError(t, err)
			// Include legacy stored drafts: the server must refuse even if
			// the card's disabled state is bypassed by a client.
			row := f.store.ads().specs[ad.ID]
			row.Platform = string(platform)
			if platform != AdPlatformXAds {
				end := f.now.AddDate(0, 0, 1)
				row.EndsOn = &end
			}
			before := len(calls.calls)
			listed, err := f.svc.ListAds(ctx(), person, ListAdsInput{ItemID: &it.ID})
			require.NoError(t, err)
			require.Len(t, listed.Ads, 1)
			require.NotEmpty(t, listed.Ads[0].NextPress.BlockedReason)
			_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: listed.Ads[0].NextPress.Hash})
			var refused *AdRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Len(t, calls.calls, before, "no unverifiable activation call")
		})
	}
}

// A daily-budget campaign is started only when what the platform reports
// (its daily budget and its end date, never the draft's) holds it to the
// lifetime cap, counted from today and from its first start.
func TestAdActivationPlatformBound(t *testing.T) {
	const (
		googleRead   = "cogny/google_ads_execute_gaql@1"
		googleStatus = "cogny/google_ads_update_campaign_status@1"
	)
	// googleAd is a paused Google ad (caps 5000/day, 30000 in all) whose
	// platform campaign reads back with budget (minor units a day; 3000, so
	// its 10 days fill the lifetime cap) and end (its last day).
	googleAd := func(t *testing.T) (*fixture, *fakeAdCalls, Ad, *int64, *string) {
		f, calls, _ := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		row := f.store.ads().specs[ad.ID]
		row.Platform, row.AccountID, row.LifetimeCapMinor = string(AdPlatformGoogleAds), "1234567890", 30000
		end := f.now.AddDate(0, 0, 9)
		row.EndsOn = &end
		budget, endsOn, status := int64(3000), end.Format(time.DateOnly), "PAUSED"
		calls.answers[googleRead] = func(AdCallInput) (AdCallResult, error) {
			camp := map[string]any{"campaign.id": "c-1", "campaign.status": status, "campaign_budget.amount_micros": fmt.Sprint(budget * 10_000),
				"customer.currency_code": "USD"}
			if endsOn != "" {
				camp["campaign.end_date_time"] = endsOn + " 23:59:59"
			}
			return AdCallResult{Data: []any{camp}}, nil
		}
		calls.answers[googleStatus] = func(in AdCallInput) (AdCallResult, error) {
			status, _ = in.Args["status"].(string)
			return AdCallResult{Text: `{"success":true}`}, nil
		}
		listed, err := f.svc.ListAds(ctx(), person, ListAdsInput{ItemID: &it.ID})
		require.NoError(t, err)
		return f, calls, listed.Ads[0], &budget, &endsOn
	}
	activate := func(f *fixture, ad Ad) (Ad, error) {
		listed, err := f.svc.ListAds(ctx(), person, ListAdsInput{ItemID: &ad.ItemID})
		if err != nil {
			return Ad{}, err
		}
		return f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: listed.Ads[0].NextPress.Hash})
	}
	refused := func(t *testing.T, calls *fakeAdCalls, err error, want string) {
		t.Helper()
		var r *AdRefusedError
		require.ErrorAs(t, err, &r)
		assert.Contains(t, r.Reason, want)
		assert.Empty(t, calls.called(googleStatus), "nothing was started")
	}

	t.Run("within the cap to the platform's end date: started", func(t *testing.T) {
		f, _, ad, _, _ := googleAd(t)
		ad, err := activate(f, ad)
		require.NoError(t, err)
		assert.Equal(t, AdActive, ad.Status)
	})
	t.Run("a daily budget raised on the platform, within the daily cap", func(t *testing.T) {
		f, calls, ad, budget, _ := googleAd(t)
		*budget = 4000 // 10 days × 4000 > 30000
		_, err := activate(f, ad)
		refused(t, calls, err, "the lifetime cap leaves")
	})
	t.Run("an end date moved later on the platform", func(t *testing.T) {
		f, calls, ad, _, endsOn := googleAd(t)
		*endsOn = f.now.AddDate(0, 0, 10).Format(time.DateOnly) // 11 days × 3000 > 30000
		_, err := activate(f, ad)
		refused(t, calls, err, "11 days")
	})
	t.Run("an end date removed on the platform", func(t *testing.T) {
		f, calls, ad, _, endsOn := googleAd(t)
		*endsOn = ""
		_, err := activate(f, ad)
		refused(t, calls, err, "end date")
	})
	// A restart, with no results synced, is bounded by what the earlier runs
	// could have spent at the budgets they ran with, even when the budget
	// is lowered and the end moved later on the platform between them.
	restart := func(t *testing.T, ranDays, newBudget, newEndDays int) error {
		t.Helper()
		f, _, ad, budget, endsOn := googleAd(t)
		ad, err := activate(f, ad)
		require.NoError(t, err)
		f.now = f.now.AddDate(0, 0, ranDays-1)
		ad, err = f.svc.PauseAd(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		f.now = f.now.AddDate(0, 0, 1)
		*budget, *endsOn = int64(newBudget), f.now.AddDate(0, 0, newEndDays-1).Format(time.DateOnly)
		_, err = activate(f, ad)
		return err
	}
	t.Run("a restart at a lowered budget and a later end, over what the earlier run left", func(t *testing.T) {
		// 4 days × 3000 = 12000 ran; 10 more × 2000 = 32000 > 30000. Pricing
		// all 14 days at the lowered 2000 (28000) would let it start.
		err := restart(t, 4, 2000, 10)
		var r *AdRefusedError
		require.ErrorAs(t, err, &r)
		assert.Contains(t, r.Reason, "earlier runs")
	})
	t.Run("a restart lowered below what the earlier run left", func(t *testing.T) {
		// 4 days × 3000 = 12000 ran; 9 more days × 2000 = 18000 fits 30000.
		require.NoError(t, restart(t, 4, 2000, 9))
	})
}

// A campaign's results carry its ads' synced spend: per ad, once per item
// row, per channel and in total, with a cost per signup only over a
// complete, single-currency signup count.
func TestAddAdSpend(t *testing.T) {
	type setup struct {
		currencies []string // one ad per entry, spending 1000 each
		rows       []AttributionRow
		hidden     int
		truncated  bool
	}
	run := func(t *testing.T, in setup) CampaignAttribution {
		t.Helper()
		f, _, _ := adsFixture(t)
		camp, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Launch"})
		require.NoError(t, err)
		day := f.now.AddDate(0, 0, -1)
		var items []string
		for i, cur := range in.currencies {
			it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatAd, Title: "Launch ad", BodyMD: "Try it", Status: ItemReview, CampaignID: camp.ID})
			require.NoError(t, err)
			items = append(items, it.ID)
			d := metaDraft(it.ID)
			d.Currency = cur
			ad, err := f.svc.SaveAdDraft(ctx(), agent, d)
			require.NoError(t, err)
			require.NoError(t, f.store.UpsertAdResults(ctx(), []*store.GtmAdResult{{OrgID: orgA, AdID: ad.ID, Day: day,
				SpendMinor: 1000, Currency: cur, Impressions: int64(100 * (i + 1)), Clicks: 10, FetchedAt: f.now}}))
		}
		out := CampaignAttribution{HiddenGroups: in.hidden, Truncated: in.truncated, Channels: []AttributionChannel{{UTMSource: "meta"}, {UTMSource: "x"}}}
		for _, r := range in.rows {
			if r.ItemID != "" {
				r.ItemID = items[0]
			}
			out.Rows = append(out.Rows, r)
		}
		require.NoError(t, f.svc.(*service).addAdSpend(ctx(), orgA, camp.ID, day, f.now, &out))
		return out
	}
	rows := []AttributionRow{{ItemID: "ad", UTMSource: "meta", Signups: 2}, {ItemID: "ad", UTMSource: "x", Signups: 1}, {UTMSource: "x", Signups: 1}}

	t.Run("totals, one allocation per item, per channel, and the cost per signup", func(t *testing.T) {
		out := run(t, setup{currencies: []string{"USD", "USD"}, rows: rows})
		require.Len(t, out.AdSpend, 2)
		assert.Equal(t, int64(2000), out.SpendMinor)
		assert.Equal(t, "USD", out.SpendCurrency)
		assert.Equal(t, int64(1000), out.Rows[0].SpendMinor, "the item's spend on its first row")
		assert.Zero(t, out.Rows[1].SpendMinor, "never twice for the same item")
		assert.Equal(t, int64(1000), out.Channels[0].SpendMinor)
		assert.Zero(t, out.Channels[1].SpendMinor)
		assert.Equal(t, int64(500), out.CostPerSignupMinor, "2000 over 4 signups")
		assert.Contains(t, out.Caveat, AdSpendCaveat)
	})
	t.Run("rounds the cost per signup up", func(t *testing.T) {
		out := run(t, setup{currencies: []string{"USD"}, rows: []AttributionRow{{UTMSource: "meta", Signups: 3}}})
		assert.Equal(t, int64(334), out.CostPerSignupMinor)
	})
	t.Run("more than one currency: no total and no cost per signup", func(t *testing.T) {
		out := run(t, setup{currencies: []string{"USD", "EUR"}, rows: rows})
		assert.Len(t, out.AdSpend, 2)
		assert.Zero(t, out.SpendMinor)
		assert.Zero(t, out.CostPerSignupMinor)
	})
	for name, in := range map[string]setup{
		"a row's signups withheld": {rows: []AttributionRow{{UTMSource: "meta", Signups: 2}, {UTMSource: "x", SignupsHidden: true}}},
		"whole groups hidden":      {rows: rows, hidden: 1},
		"the rows cut at the cap":  {rows: rows, truncated: true},
	} {
		t.Run(name+": no cost per signup on an incomplete count", func(t *testing.T) {
			in.currencies = []string{"USD"}
			out := run(t, in)
			assert.Equal(t, int64(1000), out.SpendMinor)
			assert.Zero(t, out.CostPerSignupMinor)
		})
	}
}

// An ad's earlier runs are bounded by the budgets they ran with, from their
// Activate through the day they ended, so a restart at a lower budget cannot
// hide what they could have spent.
func TestAdRunsBound(t *testing.T) {
	d0 := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at := func(days int) time.Time { return d0.AddDate(0, 0, days) }
	activate := func(days int, daily, lifetime int64, end *time.Time) *store.GtmAdAction {
		return &store.GtmAdAction{Kind: string(AdPressActivate), DecidedAt: at(days), DailyMinor: daily, LifetimeMinor: lifetime, EndsOn: end}
	}
	pause := func(days int, failed bool) *store.GtmAdAction {
		done := at(days).Add(time.Minute)
		a := &store.GtmAdAction{Kind: string(AdPressPause), DecidedAt: at(days), FinishedAt: &done}
		if failed {
			a.Error = "the platform did not answer"
		}
		return a
	}
	endOn := func(days int) *time.Time { t := at(days); return &t }
	cases := []struct {
		name    string
		actions []*store.GtmAdAction
		today   int
		want    int64
	}{
		{"never activated", []*store.GtmAdAction{{Kind: string(AdPressCreatePaused), DecidedAt: at(0)}}, 3, 0},
		// The review's case: 250/day, ending tomorrow, paused the same day.
		{"one day at 250, paused the same day", []*store.GtmAdAction{activate(0, 250, 0, endOn(1)), pause(0, false)}, 1, 250},
		// The review's other case: 100/day, four days, then paused.
		{"four days at 100", []*store.GtmAdAction{activate(0, 100, 0, endOn(4)), pause(3, false)}, 4, 400},
		{"a pause that failed does not end the run", []*store.GtmAdAction{activate(0, 100, 0, endOn(9)), pause(1, true)}, 4, 500},
		{"the next Activate ends the run", []*store.GtmAdAction{activate(0, 100, 0, endOn(9)), activate(2, 50, 0, endOn(9))}, 4, 300 + 150},
		{"cut at its end date", []*store.GtmAdAction{activate(0, 100, 0, endOn(1)), pause(5, false)}, 6, 200},
		{"a lifetime budget is its run's bound", []*store.GtmAdAction{activate(0, 0, 300, nil), pause(5, false)}, 6, 300},
		{"daily and lifetime: the lower", []*store.GtmAdAction{activate(0, 100, 150, nil), pause(5, false)}, 6, 150},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, adRunsBound(c.actions, at(c.today)))
		})
	}
}

func TestSyncAdResults(t *testing.T) {
	t.Run("stores the days and runs the armed pause once at the lifetime cap", func(t *testing.T) {
		f, calls, status := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)

		day := f.now.AddDate(0, 0, -1).Format(time.DateOnly)
		spend := "300.00"
		calls.answers[metaReport] = func(AdCallInput) (AdCallResult, error) {
			return AdCallResult{Text: fmt.Sprintf(`[{"campaign_id":"c-1","date_start":%q,"spend":%q,"impressions":"1000","clicks":"40"}]`, day, spend)}, nil
		}
		res, err := f.svc.SyncAdResults(ctx(), agent, SyncAdResultsInput{})
		require.NoError(t, err)
		require.Len(t, res.Ads, 1)
		assert.Equal(t, int64(30000), res.Ads[0].SpendMinor)
		assert.Empty(t, res.Ads[0].Error)
		assert.Empty(t, res.Ads[0].CapAlert)
		assert.Equal(t, "ACTIVE", *status)

		spend = "500.00" // the lifetime cap
		res, err = f.svc.SyncAdResults(ctx(), agent, SyncAdResultsInput{})
		require.NoError(t, err)
		assert.Equal(t, AdCapLifetime100, res.Ads[0].CapAlert)
		assert.True(t, res.Ads[0].AutoPaused)
		assert.Equal(t, "PAUSED", *status)
		last := f.store.ads().actions[len(f.store.ads().actions)-1]
		assert.True(t, last.Auto)
		assert.Equal(t, "u-admin", last.DecidedBy, "decided by the person whose Activate armed it")

		before := len(calls.called(metaStatus))
		listed, err := f.svc.ListAds(ctx(), person, ListAdsInput{ItemID: &it.ID})
		require.NoError(t, err)
		require.Len(t, listed.Ads, 1)
		ad = listed.Ads[0]
		require.NotNil(t, ad.NextPress)
		assert.Contains(t, ad.NextPress.BlockedReason, "cumulative synced spend")
		_, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		var refused *AdRefusedError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Reason, "lifetime cap")
		assert.Len(t, calls.called(metaStatus), before, "exhausted campaign is not restarted")
		res, err = f.svc.SyncAdResults(ctx(), agent, SyncAdResultsInput{})
		require.NoError(t, err)
		assert.False(t, res.Ads[0].AutoPaused, "the armed pause runs once")
		assert.Len(t, calls.called(metaStatus), before)
	})

	t.Run("an unreadable report is an error, never zeros", func(t *testing.T) {
		f, calls, _ := adsFixture(t)
		f.store.ads().specs["ad-x"] = &store.GtmAdSpec{ID: "ad-x", OrgID: orgA, ItemID: "i", Platform: string(AdPlatformMetaAds),
			AccountID: "act_42", ConnectionID: "c", Currency: "USD", DailyCapMinor: 1, LifetimeCapMinor: 1,
			Status: string(AdActive), PlatformCampaignID: "c-9", Revision: 1}
		calls.answers[metaReport] = func(AdCallInput) (AdCallResult, error) { return AdCallResult{Text: "Service down"}, nil }
		res, err := f.svc.SyncAdResults(ctx(), agent, SyncAdResultsInput{})
		require.NoError(t, err)
		require.Len(t, res.Ads, 1)
		assert.NotEmpty(t, res.Ads[0].Error)
		assert.Empty(t, f.store.ads().results["ad-x"])
	})

	t.Run("no ad calls on this server: unavailable", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.SyncAdResults(ctx(), agent, SyncAdResultsInput{})
		assert.True(t, errors.Is(err, ErrAdsUnavailable))
	})
}
