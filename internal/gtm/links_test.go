// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enableLinks turns link tagging on for orgA (whose first-party domain is
// acme.dev).
func (f *fixture) enableLinks(t *testing.T, mut func(*LinkSettingsInput)) {
	t.Helper()
	cur, err := f.svc.GetGtmSettings(ctx(), person)
	require.NoError(t, err)
	in := &LinkSettingsInput{TaggingEnabled: ptr(true)}
	if mut != nil {
		mut(in)
	}
	_, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{ExpectedRevision: cur.Revision, CRMIncludeBodies: cur.CRMIncludeBodies, Links: in})
	require.NoError(t, err)
}

func (f *fixture) linkPost(t *testing.T, a Actor, channelKey, campaignID, body string) Item {
	t.Helper()
	it, err := f.svc.CreateItem(ctx(), a, CreateItemInput{
		Format: FormatShortPost, Title: "Post", BodyMD: body, ChannelID: f.channel(t, channelKey).ID, CampaignID: campaignID, Status: ItemReview,
	})
	require.NoError(t, err)
	return it
}

func TestLinkTagging_OffUntilTheOrgTurnsItOn(t *testing.T) {
	f := newFixture(t)
	set, err := f.svc.GetGtmSettings(ctx(), person)
	require.NoError(t, err)
	assert.Equal(t, LinkSettings{SkipChannelTypes: []string{"forum", "community"}, EmailContent: UTMEmailContentCampaign}, set.Links)

	it := f.linkPost(t, person, "linkedin", "", "https://acme.dev/forge")
	assert.Equal(t, "https://acme.dev/forge", it.BodyMD, "nothing is tagged by default")
	assert.Zero(t, it.TaggedLinks)
	assert.Empty(t, it.LinkNote)

	t.Run("turning it on needs first-party domains", func(t *testing.T) {
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.UpdateGtmSettings(ctx(), other, UpdateGtmSettingsInput{Links: &LinkSettingsInput{TaggingEnabled: ptr(true)}})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "links.tagging_enabled", ve.Field)
	})
	t.Run("only a person changes it", func(t *testing.T) {
		_, err := f.svc.UpdateGtmSettings(ctx(), agent, UpdateGtmSettingsInput{Links: &LinkSettingsInput{TaggingEnabled: ptr(true)}})
		require.ErrorIs(t, err, ErrPersonOnly)
	})
	t.Run("a settings write that leaves the links out keeps them", func(t *testing.T) {
		f.enableLinks(t, func(in *LinkSettingsInput) { in.EmailContent = ptr(UTMEmailContentOff) })
		cur, err := f.svc.GetGtmSettings(ctx(), person)
		require.NoError(t, err)
		next, err := f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{ExpectedRevision: cur.Revision, CRMIncludeBodies: true})
		require.NoError(t, err)
		assert.True(t, next.CRMIncludeBodies)
		assert.Equal(t, LinkSettings{TaggingEnabled: true, SkipChannelTypes: []string{"forum", "community"}, EmailContent: UTMEmailContentOff}, next.Links)
	})
	t.Run("an existing item is not rewritten; its next save tags it", func(t *testing.T) {
		stored, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, "https://acme.dev/forge", stored.BodyMD)
		saved := f.update(t, person, stored, func(in *UpdateItemInput) { in.Title = ptr("Post 2") })
		assert.Equal(t, "https://acme.dev/forge?utm_source=linkedin&utm_medium=social&utm_content="+it.ID, saved.BodyMD)
		assert.Equal(t, 1, saved.TaggedLinks)
	})
}

func TestLinkTagging_TagsAnAgentsDraftBeforeItsSnapshot(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Agentic Cloud"})
	require.NoError(t, err)
	it := f.linkPost(t, agent, "linkedin", c.ID, "Read [this](https://acme.dev/forge) and https://example.com.")
	want := "Read [this](https://acme.dev/forge?utm_source=linkedin&utm_medium=social&utm_campaign=agentic-cloud&utm_content=" + it.ID + ") and https://example.com."
	assert.Equal(t, want, it.BodyMD)
	assert.Equal(t, 1, it.TaggedLinks)
	assert.Equal(t, want, f.store.items[it.ID].AgentBodyMd, "the agent's snapshot is the tagged body")

	stored, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: c.ID})
	require.NoError(t, err)
	assert.Equal(t, "agentic-cloud", stored.Campaign.UTMCampaign)
	assert.Equal(t, c.Revision, stored.Campaign.Revision, "assigning the key is no person's edit")

	approved := f.approveItem(t, it)
	assert.Equal(t, want, approved.BodyMD)
	assert.Equal(t, []DraftFeedbackKind{FeedbackApprovedAsIs}, kindsOf(f.store.feedback), "the tags are no person's edit")
}

func TestLinkTagging_ExistingAgentDraftFeedback(t *testing.T) {
	for _, editBody := range []bool{false, true} {
		name := "title only"
		if editBody {
			name = "real body edit"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			it := f.linkPost(t, agent, "linkedin", "", "Read https://acme.dev/forge")
			f.enableLinks(t, nil)
			saved := f.update(t, person, it, func(in *UpdateItemInput) {
				in.Title = ptr("New title")
				if editBody {
					in.BodyMD = ptr("Try https://acme.dev/forge")
				}
			})
			taggedAgent := "Read https://acme.dev/forge?utm_source=linkedin&utm_medium=social&utm_content=" + it.ID
			assert.Equal(t, taggedAgent, f.store.items[it.ID].AgentBodyMd)
			assert.Equal(t, 1, saved.TaggedLinks)
			if editBody {
				require.Equal(t, []DraftFeedbackKind{FeedbackEdit}, kindsOf(f.store.feedback))
				assert.Equal(t, taggedAgent, f.store.feedback[0].BeforeMd)
				assert.Equal(t, saved.BodyMD, f.store.feedback[0].AfterMd)
				assert.EqualValues(t, 1, f.store.feedback[0].Distance)
			} else {
				assert.Empty(t, f.store.feedback, "automatic tags are not a person's edit")
			}
			f.approveItem(t, saved)
			if editBody {
				assert.Equal(t, []DraftFeedbackKind{FeedbackEdit, FeedbackApprovedAfterEdit}, kindsOf(f.store.feedback))
			} else {
				assert.Equal(t, []DraftFeedbackKind{FeedbackApprovedAsIs}, kindsOf(f.store.feedback))
				assert.Zero(t, f.store.feedback[0].Distance)
			}
		})
	}
}

func TestLinkTagging_NeverTagsAtApprovalOrAfter(t *testing.T) {
	f := newFixture(t)
	untagged := f.linkPost(t, person, "linkedin", "", "https://acme.dev/a")
	f.enableLinks(t, nil)

	t.Run("approving an untagged item approves what the person saw", func(t *testing.T) {
		approved := f.approveItem(t, untagged)
		assert.Equal(t, ItemApproved, approved.Status)
		assert.Equal(t, "https://acme.dev/a", approved.BodyMD)
	})
	t.Run("relinking an approved item's campaign does not retag it", func(t *testing.T) {
		it := f.linkPost(t, person, "linkedin", "", "https://acme.dev/b")
		approved := f.approveItem(t, it)
		c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Later"})
		require.NoError(t, err)
		moved := f.update(t, person, approved, func(in *UpdateItemInput) { in.CampaignID = &c.ID })
		assert.Equal(t, ItemApproved, moved.Status)
		assert.Equal(t, approved.BodyMD, moved.BodyMD)
		assert.NotContains(t, moved.BodyMD, "utm_campaign")
	})
	t.Run("an edit to an approved item is a content change: back to review, tagged", func(t *testing.T) {
		it := f.linkPost(t, person, "linkedin", "", "x")
		approved := f.approveItem(t, it)
		edited := f.update(t, person, approved, withBody("https://acme.dev/c"))
		assert.Equal(t, ItemReview, edited.Status)
		assert.Contains(t, edited.BodyMD, "https://acme.dev/c?utm_source=linkedin")
	})
}

func TestLinkTagging_WhatIsLeftUntagged(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	const body = "https://acme.dev/x"
	for _, c := range []struct {
		name, channel string
		mut           func(*CreateItemInput)
		note          string
	}{
		{"a forum channel, by default", "hacker-news", nil, noteSkipChannel},
		{"the org's own site", "blog", nil, noteOwnSite},
		{"no channel", "", nil, noteNoChannel},
		{"an item turned off", "linkedin", func(in *CreateItemInput) { in.UTMTagging = UTMTaggingOff }, noteItemOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := CreateItemInput{Format: FormatShortPost, Title: "t", BodyMD: body}
			if c.channel != "" {
				in.ChannelID = f.channel(t, c.channel).ID
			}
			if c.mut != nil {
				c.mut(&in)
			}
			it, err := f.svc.CreateItem(ctx(), person, in)
			require.NoError(t, err)
			assert.Equal(t, body, it.BodyMD)
			assert.Equal(t, c.note, it.LinkNote)
			got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
			require.NoError(t, err)
			assert.Equal(t, c.note, got.LinkNote, "a read says why too")
		})
	}
	t.Run("a forum channel set to TAG is tagged", func(t *testing.T) {
		hn := f.channel(t, "hacker-news")
		_, err := f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: hn.ID, ExpectedRevision: hn.Revision, LinkTagging: ptr(ChannelLinkTaggingTag), UTMSource: ptr("hn")})
		require.NoError(t, err)
		it := f.linkPost(t, person, "hacker-news", "", body)
		assert.Contains(t, it.BodyMD, "?utm_source=hn&utm_medium=social&")
	})
	t.Run("no first-party domain", func(t *testing.T) {
		f.store.firstParty[orgA].Domains = nil
		defer func() { f.store.firstParty[orgA].Domains = []string{"acme.dev"} }()
		it := f.linkPost(t, person, "linkedin", "", body)
		assert.Equal(t, body, it.BodyMD)
		assert.Equal(t, noteNoDomains, it.LinkNote)
	})
}

func TestLinkTagging_EmailsCarryTheirStepNeverAnID(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	email := f.channel(t, "email").ID
	first, err := f.svc.CreateItem(ctx(), person, CreateItemInput{
		Format: FormatColdOutreach, Title: "Hi", BodyMD: "Have a look: https://acme.dev/forge", ChannelID: email,
		EmailTo: []string{"a@example.com"}, EmailSubject: "Your repo",
	})
	require.NoError(t, err)
	assert.Equal(t, "Have a look: https://acme.dev/forge?utm_source=email&utm_medium=email&utm_content=step-1", first.BodyMD)
	assert.NotContains(t, first.BodyMD, first.ID)

	next, err := f.svc.CreateItem(ctx(), person, CreateItemInput{
		Format: FormatColdOutreach, Title: "Hi again", BodyMD: "https://acme.dev/docs", FollowUpOfItemID: first.ID, FollowUpAfterDays: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, "https://acme.dev/docs?utm_source=email&utm_medium=email&utm_content=step-2", next.BodyMD)

	t.Run("the approved hash is the stored, tagged body's, and that is what is sent", func(t *testing.T) {
		approved := f.approveItem(t, first)
		sent, err := f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.NoError(t, err)
		assert.Equal(t, ApprovalHash(approved), sent.ApprovalHash)
		require.Equal(t, 1, f.email.CallCount("Send"))
		msg := f.email.Calls("Send")[0].Args[3].(EmailMessage)
		assert.Equal(t, first.BodyMD, msg.BodyMD)
	})
	t.Run("email content OFF tags no email", func(t *testing.T) {
		f.enableLinks(t, func(in *LinkSettingsInput) { in.EmailContent = ptr(UTMEmailContentOff) })
		it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{
			Format: FormatEmail, Title: "Hi", BodyMD: "https://acme.dev", ChannelID: email, EmailTo: []string{"b@example.com"}, EmailSubject: "S",
		})
		require.NoError(t, err)
		assert.Equal(t, "https://acme.dev", it.BodyMD)
		assert.Equal(t, noteEmailOff, it.LinkNote)
	})
}

func TestCampaignUTMKeys(t *testing.T) {
	f := newFixture(t)
	f.enableLinks(t, nil)
	a, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Launch"})
	require.NoError(t, err)
	b, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Launch!"})
	require.NoError(t, err)
	f.linkPost(t, person, "linkedin", a.ID, "https://acme.dev")
	f.linkPost(t, person, "linkedin", b.ID, "https://acme.dev")
	keyOf := func(id string) string {
		c, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: id})
		require.NoError(t, err)
		return c.Campaign.UTMCampaign
	}
	assert.Equal(t, "launch", keyOf(a.ID))
	assert.Equal(t, "launch-2", keyOf(b.ID), "a collision takes the next suffix")

	t.Run("a person renames it; the old key stays the campaign's", func(t *testing.T) {
		got, err := f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: a.ID, ExpectedRevision: a.Revision, UTMCampaign: ptr("spring-launch")})
		require.NoError(t, err)
		assert.Equal(t, "spring-launch", got.UTMCampaign)
		old, err := f.store.GetCampaignUTMKey(ctx(), orgA, "launch")
		require.NoError(t, err)
		assert.Equal(t, a.ID, old.CampaignID)

		cur, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: b.ID})
		require.NoError(t, err)
		_, err = f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: b.ID, ExpectedRevision: cur.Campaign.Revision, UTMCampaign: ptr("launch")})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve, "another campaign's old key is refused")
		assert.Equal(t, "utm_campaign", ve.Field)
		assert.Contains(t, ve.Reason, "already used by Launch")
	})
	t.Run("a malformed key is refused", func(t *testing.T) {
		_, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", UTMCampaign: "Not A Slug"})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
	t.Run("a key set at creation is used", func(t *testing.T) {
		c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", UTMCampaign: "my-key"})
		require.NoError(t, err)
		it := f.linkPost(t, person, "x", c.ID, "https://acme.dev")
		assert.Contains(t, it.BodyMD, "utm_campaign=my-key")
	})
}
