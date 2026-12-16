// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPGStoreAds(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	at := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return at }}})
	item, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatAd, Title: "Ad", BodyMD: "Try it", Status: ItemReview})
	require.NoError(t, err)
	ad, err := svc.SaveAdDraft(ctx, agent, metaDraft(item.ID))
	require.NoError(t, err)
	row, err := st.GetAdSpec(ctx, orgA, ad.ID)
	require.NoError(t, err)
	_, err = st.GetAdSpec(ctx, orgB, ad.ID)
	require.ErrorIs(t, err, ErrNotFound)

	otherItem, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatAd, Title: "Other ad", BodyMD: "Try it"})
	require.NoError(t, err)
	bad := *row
	bad.ID, bad.OrgID, bad.ItemID = "cross-tenant", orgB, otherItem.ID
	var link *LinkError
	require.ErrorAs(t, st.CreateAdSpec(ctx, &bad), &link)
	assert.Equal(t, "item_id", link.Field)

	campaign, err := svc.CreateCampaign(ctx, Actor{UserID: person.UserID, OrgID: orgB, Kind: ActorPerson}, CreateCampaignInput{Name: "Other tenant"})
	require.NoError(t, err)
	row.CampaignID = &campaign.ID
	require.ErrorAs(t, st.UpdateAdSpec(ctx, row, row.Revision), &link)
	assert.Equal(t, "campaign_id", link.Field)
	row.CampaignID = nil
	row.LastError = "persisted"
	require.NoError(t, st.UpdateAdSpec(ctx, row, row.Revision))
	saved, err := st.GetAdSpec(ctx, orgA, ad.ID)
	require.NoError(t, err)
	assert.Equal(t, "persisted", saved.LastError)
	require.ErrorIs(t, st.UpdateAdSpec(ctx, row, row.Revision-1), ErrRevisionConflict)

	result := &store.GtmAdResult{OrgID: orgA, AdID: ad.ID, Day: at, SpendMinor: 100, Currency: "USD", Impressions: 10, Clicks: 2, FetchedAt: at}
	require.NoError(t, st.UpsertAdResults(ctx, []*store.GtmAdResult{result}))
	result.SpendMinor = 250
	require.NoError(t, st.UpsertAdResults(ctx, []*store.GtmAdResult{result}))
	totals, err := st.AdSpendTotals(ctx, orgA, []string{ad.ID}, time.Time{}, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, int64(250), totals[ad.ID].SpendMinor)
	totals, err = st.AdSpendTotals(ctx, orgB, []string{ad.ID}, time.Time{}, time.Time{})
	require.NoError(t, err)
	assert.Empty(t, totals)
	result.OrgID, result.Day = orgB, at.AddDate(0, 0, 1)
	err = st.UpsertAdResults(ctx, []*store.GtmAdResult{result})
	require.Error(t, err)
	assert.Equal(t, "gtm_ad_results_ad_same_org_fkey", orm.ConstraintName(err))
	action := &store.GtmAdAction{ID: "cross-action", OrgID: orgB, AdID: ad.ID, Kind: string(AdPressActivate), Calls: []byte(`[]`), ArgsHash: "hash", DecidedBy: "person", DecidedAt: at}
	require.Error(t, st.InsertAdAction(ctx, action))
	caps := &store.GtmAdCap{OrgID: orgA, Currency: "USD", MaxDailyMinor: 100, MaxLifetimeMinor: 1000, UpdatedBy: "person", UpdatedAt: at}
	require.NoError(t, st.PutAdCaps(ctx, caps))
	caps.MaxDailyMinor = 200
	require.NoError(t, st.PutAdCaps(ctx, caps))
	gotCaps, err := st.GetAdCaps(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, int64(200), gotCaps.MaxDailyMinor)
	caps.MaxLifetimeMinor = 1
	require.Error(t, st.PutAdCaps(ctx, caps))
}
