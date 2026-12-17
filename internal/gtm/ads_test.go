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
			return AdCallResult{Text: fmt.Sprintf(`[{"id":"c-1","status":%q,"lifetime_budget":"5000"}]`, status)}, nil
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
			return AdCallResult{Text: `[{"id":"c-1","status":"PAUSED","lifetime_budget":"60000"}]`}, nil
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
			"a daily budget with no lifetime limit":      `"daily_budget":"5000"`,
			"a lifetime-only budget above the daily cap": `"lifetime_budget":"9000"`,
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

func TestSyncAdResults(t *testing.T) {
	t.Run("stores the days and runs the armed pause once at the lifetime cap", func(t *testing.T) {
		f, calls, status := adsFixture(t)
		setCaps(t, f)
		it := adItem(t, f, ItemReview)
		ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
		require.NoError(t, err)
		ad, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
		require.NoError(t, err)
		ad, err = f.svc.ActivateAd(ctx(), admin, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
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
