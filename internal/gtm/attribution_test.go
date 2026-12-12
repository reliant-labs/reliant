// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A campaign's results join the analytics rows to its items (a post by id,
// an email by its step) and to the org's channels (by utm_source, the
// override first), sum the shown counts per channel, and say when a sum
// leaves a withheld count out.
func TestGetCampaignAttribution(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Launch"})
	require.NoError(t, err)

	t.Run("a campaign never tagged reads nothing", func(t *testing.T) {
		res, err := f.svc.GetCampaignAttribution(ctx(), person, GetCampaignAttributionInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.True(t, res.NotTagged)
		assert.Empty(t, res.Rows)
		assert.Zero(t, f.analytics.CallCount("Query"))
	})

	post := f.linkPost(t, person, "linkedin", c.ID, "https://acme.dev")
	hn := f.channel(t, "hacker-news")
	_, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: hn.ID, ExpectedRevision: hn.Revision, UTMSource: ptr("hn")})
	require.NoError(t, err)
	var got AnalyticsQuery
	f.analytics.QueryFunc = func(_ context.Context, _, _ string, q AnalyticsQuery) (AnalyticsResult, error) {
		got = q
		return AnalyticsResult{Template: q.Template, From: q.From, To: q.To, HiddenGroups: 1, Rows: []AnalyticsRow{
			{Campaign: "launch", Content: post.ID, Source: "linkedin", Visitors: 40, Signups: 3, Count: 40},
			{Campaign: "launch", Content: OtherContent, Source: "linkedin", Visitors: 4, Count: 4, Hidden: HiddenSignups},
			{Campaign: "launch", Content: "step-2", Source: "email", Visitors: 6, Count: 6},
			{Campaign: "launch", Content: post.ID, Source: "hn", Visitors: 3, Count: 3},
		}}, nil
	}
	res, err := f.svc.GetCampaignAttribution(ctx(), person, GetCampaignAttributionInput{CampaignID: c.ID, Environment: "prod"})
	require.NoError(t, err)
	assert.Equal(t, AnalyticsCampaignAttribution, got.Template)
	assert.Equal(t, "prod", got.Environment)
	assert.Equal(t, DefaultAttributionWindow, got.To.Sub(got.From), "the last 30 days by default")
	assert.Equal(t, f.now, got.To)
	assert.Equal(t, AttributionCaveat, res.Caveat)
	assert.Equal(t, 1, res.HiddenGroups)
	require.Len(t, res.Rows, 4)
	assert.Equal(t, AttributionRow{UTMCampaign: "launch", UTMContent: post.ID, UTMSource: "linkedin", ItemID: post.ID, ItemTitle: "Post", ItemFormat: FormatShortPost,
		ChannelID: f.channel(t, "linkedin").ID, VisitorDays: 40, Signups: 3}, res.Rows[0])
	assert.True(t, res.Rows[1].SignupsHidden)
	assert.Empty(t, res.Rows[1].ItemID, "(other) is no item")
	assert.Equal(t, 2, res.Rows[2].EmailStep)
	assert.Equal(t, f.channel(t, "email").ID, res.Rows[2].ChannelID)
	assert.Equal(t, hn.ID, res.Rows[3].ChannelID, "a channel's utm_source override finds it")
	assert.Equal(t, []AttributionChannel{
		{UTMSource: "linkedin", ChannelID: f.channel(t, "linkedin").ID, VisitorDays: 44, Signups: 3, Partial: true},
		{UTMSource: "email", ChannelID: f.channel(t, "email").ID, VisitorDays: 6},
		{UTMSource: "hn", ChannelID: hn.ID, VisitorDays: 3},
	}, res.Channels)

	t.Run("a window of its own", func(t *testing.T) {
		from := f.now.Add(-7 * 24 * time.Hour)
		_, err := f.svc.GetCampaignAttribution(ctx(), person, GetCampaignAttributionInput{CampaignID: c.ID, From: from})
		require.NoError(t, err)
		assert.Equal(t, from, got.From)
	})
	t.Run("another org's campaign is not found", func(t *testing.T) {
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.GetCampaignAttribution(ctx(), other, GetCampaignAttributionInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound)
	})
	t.Run("analytics not configured is ErrAnalyticsUnavailable", func(t *testing.T) {
		svc := New(Deps{Store: f.store, Gate: allowGate(orgA)})
		_, err := svc.GetCampaignAttribution(ctx(), person, GetCampaignAttributionInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrAnalyticsUnavailable)
	})
}
