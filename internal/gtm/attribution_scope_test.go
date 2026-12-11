// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// campaign_attribution reads the org's own keys of the campaign (every one
// it has had) and its posts' ids, whatever the caller set, and refuses a
// campaign of another org or one never tagged.
func TestReadProductAnalytics_CampaignAttributionScope(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	var got AnalyticsQuery
	f.analytics.QueryFunc = func(_ context.Context, _, _ string, q AnalyticsQuery) (AnalyticsResult, error) {
		got = q
		return AnalyticsResult{Template: q.Template}, nil
	}
	c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Launch"})
	require.NoError(t, err)
	read := func(a Actor, campaignID string) error {
		_, err := f.svc.ReadProductAnalytics(ctx(), a, AnalyticsQuery{Template: AnalyticsCampaignAttribution, CampaignID: campaignID, Campaigns: []string{"someone-elses"}})
		return err
	}
	var ve *ValidationError
	require.ErrorAs(t, read(agent, c.ID), &ve, "no link of it was tagged yet")
	assert.Equal(t, "campaign_id", ve.Field)

	post := f.linkPost(t, person, "linkedin", c.ID, "https://acme.dev")
	_, err = f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatColdOutreach, Title: "Hi", BodyMD: "https://acme.dev", ChannelID: f.channel(t, "email").ID,
		CampaignID: c.ID, EmailTo: []string{"a@example.com"}, EmailSubject: "S"})
	require.NoError(t, err)
	cur, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: c.ID})
	require.NoError(t, err)
	_, err = f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: cur.Campaign.Revision, UTMCampaign: ptr("spring")})
	require.NoError(t, err)

	require.NoError(t, read(agent, c.ID))
	assert.ElementsMatch(t, []string{"launch", "spring"}, got.Campaigns, "its keys, the renamed one too; never the caller's")
	assert.Equal(t, []string{post.ID}, got.Contents, "its posts' ids; an email's content is its step")
	assert.Equal(t, DefaultSignupEvents, got.Events)

	t.Run("another org's campaign is not found", func(t *testing.T) {
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		require.ErrorIs(t, read(other, c.ID), ErrNotFound)
	})
	t.Run("a campaign only for campaign_attribution", func(t *testing.T) {
		_, err := f.svc.ReadProductAnalytics(ctx(), agent, AnalyticsQuery{Template: AnalyticsEventCounts, CampaignID: c.ID})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}
