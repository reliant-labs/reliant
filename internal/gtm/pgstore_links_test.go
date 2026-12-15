// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Link tagging over a migrated Postgres: the settings round-trip with the
// rest of the row and keep the event preferences, a campaign's key is set
// once without moving its revision, the key history keeps a key to one
// campaign, and a tagged item is stored as tagged.
func TestPGStoreLinks(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)})

	t.Run("settings: the defaults, a write, and the event preferences kept", func(t *testing.T) {
		set, err := svc.GetGtmSettings(ctx, person)
		require.NoError(t, err)
		assert.Equal(t, DefaultLinkSettings(), set.Links)

		_, err = svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{Links: &LinkSettingsInput{TaggingEnabled: ptr(true)}})
		require.ErrorIs(t, err, ErrInvalidArgument, "no first-party domain yet")
		_, err = svc.UpdateFirstPartySources(ctx, person, UpdateFirstPartySourcesInput{Domains: []string{"acme.dev"}})
		require.NoError(t, err)

		set, err = svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{Links: &LinkSettingsInput{
			TaggingEnabled: ptr(true), SkipChannelTypes: &[]string{"forum"}, EmailContent: ptr(UTMEmailContentOff),
		}})
		require.NoError(t, err)
		assert.Equal(t, LinkSettings{TaggingEnabled: true, SkipChannelTypes: []string{"forum"}, EmailContent: UTMEmailContentOff}, set.Links)

		row, err := st.GetOrgSettings(ctx, orgA)
		require.NoError(t, err)
		row.EventHomeLabel = "Miami"
		require.NoError(t, st.PutEventPreferences(ctx, row, row.Revision))
		set, err = svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{ExpectedRevision: row.Revision + 1, CRMIncludeBodies: true})
		require.NoError(t, err)
		assert.True(t, set.CRMIncludeBodies)
		assert.Equal(t, LinkSettings{TaggingEnabled: true, SkipChannelTypes: []string{"forum"}, EmailContent: UTMEmailContentOff}, set.Links, "left out, kept")
		row, err = st.GetOrgSettings(ctx, orgA)
		require.NoError(t, err)
		assert.Equal(t, "Miami", row.EventHomeLabel)
	})

	t.Run("a campaign key is set once and recorded", func(t *testing.T) {
		c, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Launch"})
		require.NoError(t, err)
		require.NoError(t, st.SetCampaignUTMKey(ctx, orgA, c.ID, "launch", t0))
		got, err := st.GetCampaign(ctx, orgA, c.ID)
		require.NoError(t, err)
		assert.Equal(t, "launch", got.UtmCampaign)
		assert.Equal(t, c.Revision, got.Revision)
		require.ErrorIs(t, st.SetCampaignUTMKey(ctx, orgA, c.ID, "other", t0), ErrRevisionConflict, "a campaign with a key keeps it")

		k, err := st.GetCampaignUTMKey(ctx, orgA, "launch")
		require.NoError(t, err)
		assert.Equal(t, c.ID, k.CampaignID)
		_, err = st.GetCampaignUTMKey(ctx, orgB, "launch")
		require.ErrorIs(t, err, ErrNotFound, "a key is per org")
		require.NoError(t, st.RecordCampaignUTMKey(ctx, &store.GtmCampaignUtmKey{OrgID: orgA, UtmCampaign: "launch", CampaignID: c.ID, CreatedAt: t0}), "recording it again is a no-op")

		renamed, err := svc.UpdateCampaign(ctx, person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, UTMCampaign: ptr("spring")})
		require.NoError(t, err)
		assert.Equal(t, "spring", renamed.UTMCampaign)
		k, err = st.GetCampaignUTMKey(ctx, orgA, "spring")
		require.NoError(t, err)
		assert.Equal(t, c.ID, k.CampaignID)
		keys, err := st.ListCampaignUTMKeys(ctx, orgA, c.ID)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"launch", "spring"}, keys, "every key it has had")
		none, err := st.ListCampaignUTMKeys(ctx, orgB, c.ID)
		require.NoError(t, err)
		assert.Empty(t, none, "keys are per org")
	})

	t.Run("a tagged item is stored tagged, with its id assigned up front", func(t *testing.T) {
		chans, err := svc.ListChannels(ctx, person, ListChannelsInput{})
		require.NoError(t, err)
		var linkedin string
		for _, ch := range chans.Channels {
			if ch.Key == "linkedin" {
				linkedin = ch.ID
			}
		}
		it, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatShortPost, Title: "t", BodyMD: "https://acme.dev/x", ChannelID: linkedin})
		require.NoError(t, err)
		row, err := st.GetItem(ctx, orgA, it.ID)
		require.NoError(t, err)
		assert.Equal(t, "https://acme.dev/x?utm_source=linkedin&utm_medium=social&utm_content="+it.ID, row.BodyMd)
		assert.Equal(t, string(UTMTaggingAuto), row.UtmTagging)

		off, err := svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, UTMTagging: ptr(UTMTaggingOff)})
		require.NoError(t, err)
		assert.Equal(t, UTMTaggingOff, off.UTMTagging)
		assert.Equal(t, row.BodyMd, off.BodyMD, "turning it off strips nothing")
	})
}
