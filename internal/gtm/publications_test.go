// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// post makes a post of format on the org's seeded channel key and walks it,
// as a person, to status.
func (f *fixture) post(t *testing.T, format ItemFormat, key string, status ItemStatus) Item {
	t.Helper()
	it := f.itemAt(t, format, ItemDraft)
	ch := f.channel(t, key)
	it, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, ChannelID: &ch.ID})
	require.NoError(t, err)
	for _, st := range map[ItemStatus][]ItemStatus{
		ItemDraft:     nil,
		ItemReview:    {ItemReview},
		ItemApproved:  {ItemApproved},
		ItemScheduled: {ItemApproved, ItemScheduled},
		ItemPaused:    {ItemPaused},
	}[status] {
		in := UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(st)}
		if st == ItemScheduled {
			when := t0.Add(24 * time.Hour)
			in.ScheduledAt = &when
		}
		it, err = f.svc.UpdateItem(ctx(), person, in)
		require.NoError(t, err)
	}
	require.Equal(t, status, it.Status)
	return it
}

func TestComposeNetworkOf(t *testing.T) {
	for key, want := range map[string]string{
		"linkedin": NetworkLinkedIn, "x": NetworkX, "twitter": NetworkX, "bluesky": NetworkBluesky, "Bsky": NetworkBluesky,
		"reddit": NetworkReddit, "hacker-news": NetworkHackerNews, "hn": NetworkHackerNews,
		"youtube": "", "blog": "", "email": "", "website": "", "": "",
	} {
		assert.Equal(t, want, ComposeNetworkOf(key), key)
	}
	f := newFixture(t)
	assert.Equal(t, NetworkLinkedIn, f.channel(t, "linkedin").ComposeNetwork, "a read channel carries it")
	assert.Empty(t, f.channel(t, "youtube").ComposeNetwork)
}

func TestCheckPostURL(t *testing.T) {
	for _, c := range []struct {
		network, url string
		ok           bool
	}{
		{NetworkLinkedIn, "https://www.linkedin.com/feed/update/urn:li:activity:1/", true},
		{NetworkLinkedIn, "https://linkedin.com/posts/me_slug-activity-1-abcd", true},
		{NetworkLinkedIn, "http://www.linkedin.com/feed/update/urn:li:activity:1/", false},
		{NetworkLinkedIn, "https://linkedin.com.evil.example/p", false},
		{NetworkLinkedIn, "https://notlinkedin.com/p", false},
		{NetworkLinkedIn, "https://user@www.linkedin.com/p", false},
		{NetworkX, "https://x.com/me/status/1", true},
		{NetworkX, "https://mobile.twitter.com/me/status/1", true},
		{NetworkX, "https://bsky.app/profile/me/post/1", false},
		{NetworkBluesky, "https://bsky.app/profile/me.bsky.social/post/3k", true},
		{NetworkReddit, "https://old.reddit.com/r/golang/comments/abc/t/", true},
		{NetworkReddit, "https://redd.it/abc", true},
		{NetworkHackerNews, "https://news.ycombinator.com/item?id=1", true},
		{NetworkHackerNews, "https://ycombinator.com/item?id=1", false},
		{NetworkHackerNews, "", false},
		{NetworkHackerNews, "news.ycombinator.com/item?id=1", false},
	} {
		err := checkPostURL(c.network, c.url)
		if c.ok {
			assert.NoError(t, err, "%s %s", c.network, c.url)
		} else {
			var ve *ValidationError
			assert.ErrorAs(t, err, &ve, "%s %s", c.network, c.url)
		}
	}
}

func TestComposeHash(t *testing.T) {
	base := composeHash("it1", 3, NetworkX, "Title", "Body")
	assert.Len(t, base, 64)
	assert.Equal(t, base, composeHash("it1", 3, NetworkX, "Title", "Body"), "stable")
	for name, h := range map[string]string{
		"id":       composeHash("it2", 3, NetworkX, "Title", "Body"),
		"revision": composeHash("it1", 4, NetworkX, "Title", "Body"),
		"network":  composeHash("it1", 3, NetworkLinkedIn, "Title", "Body"),
		"title":    composeHash("it1", 3, NetworkX, "Title2", "Body"),
		"body":     composeHash("it1", 3, NetworkX, "Title", "Body2"),
		"boundary": composeHash("it1", 3, NetworkX, "TitleB", "ody"),
	} {
		assert.NotEqual(t, base, h, name)
	}
}

func TestRecordItemPublication(t *testing.T) {
	t.Run("a person records an approved post: the item is PUBLISHED with the URL and a COMPOSE publication", func(t *testing.T) {
		f := newFixture(t)
		it := f.post(t, FormatShortPost, "linkedin", ItemApproved)
		ch := f.channel(t, "linkedin")
		url := "https://www.linkedin.com/feed/update/urn:li:activity:7/"
		got, pub, err := f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{
			ItemID: it.ID, ChannelID: ch.ID, PostURL: url, ExpectedRevision: ptr(it.Revision),
		})
		require.NoError(t, err)
		assert.Equal(t, ItemPublished, got.Status)
		assert.Equal(t, url, got.PublishedURL)
		assert.Greater(t, got.Revision, it.Revision)
		require.NotNil(t, got.LatestPublication)
		assert.Equal(t, pub, *got.LatestPublication)

		assert.Equal(t, PublicationPublished, pub.Status)
		assert.Equal(t, PublicationSourceCompose, pub.Source)
		assert.Equal(t, NetworkLinkedIn, pub.IntegrationKind)
		assert.Equal(t, it.ID, pub.ItemID)
		assert.Equal(t, ch.ID, pub.ChannelID)
		assert.Equal(t, it.Revision, pub.ItemRevision, "the revision the person took to the compose page")
		assert.Equal(t, composeHash(it.ID, it.Revision, NetworkLinkedIn, it.Title, it.BodyMD), pub.ApprovalHash)
		assert.Equal(t, url, pub.PostURL)
		assert.Equal(t, person.UserID, pub.ApprovedBy)
		assert.Empty(t, pub.ExternalPostID)
		require.NotNil(t, pub.PublishedAt)
		assert.True(t, pub.PublishedAt.Equal(t0))

		read, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		require.NotNil(t, read.LatestPublication, "GetItem carries the newest publication")
		assert.Equal(t, pub.ID, read.LatestPublication.ID)

		_, _, err = f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{ItemID: it.ID, ChannelID: ch.ID, PostURL: url})
		var te *TransitionError
		require.ErrorAs(t, err, &te, "a PUBLISHED item is not recorded again")
	})

	t.Run("a SCHEDULED post may be recorded; a LONG_POST too", func(t *testing.T) {
		f := newFixture(t)
		it := f.post(t, FormatLongPost, "x", ItemScheduled)
		got, _, err := f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{
			ItemID: it.ID, ChannelID: f.channel(t, "x").ID, PostURL: "https://x.com/me/status/1",
		})
		require.NoError(t, err)
		assert.Equal(t, ItemPublished, got.Status)
	})

	t.Run("a GetItem of an item never published has no publication", func(t *testing.T) {
		f := newFixture(t)
		it := f.post(t, FormatShortPost, "x", ItemApproved)
		read, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Nil(t, read.LatestPublication)
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		f := newFixture(t)
		approved := f.post(t, FormatShortPost, "x", ItemApproved)
		x := f.channel(t, "x")
		good := func() RecordItemPublicationInput {
			return RecordItemPublicationInput{ItemID: approved.ID, ChannelID: x.ID, PostURL: "https://x.com/me/status/1"}
		}
		var (
			ve *ValidationError
			te *TransitionError
			po *PersonOnlyError
			rc *RevisionConflictError
		)
		_, _, err := f.svc.RecordItemPublication(ctx(), agent, good())
		require.ErrorAs(t, err, &po, "an agent never records a publication")

		in := good()
		in.PostURL = "https://www.linkedin.com/feed/update/urn:li:activity:1/"
		_, _, err = f.svc.RecordItemPublication(ctx(), person, in)
		require.ErrorAs(t, err, &ve, "the URL is on the channel's network")
		assert.Equal(t, "post_url", ve.Field)

		in = good()
		in.PostURL = "http://x.com/me/status/1"
		_, _, err = f.svc.RecordItemPublication(ctx(), person, in)
		require.ErrorAs(t, err, &ve, "https only")

		in = good()
		in.ExpectedRevision = ptr(approved.Revision - 1)
		_, _, err = f.svc.RecordItemPublication(ctx(), person, in)
		require.ErrorAs(t, err, &rc, "an older revision than the item's")

		in = good()
		in.ChannelID = f.channel(t, "linkedin").ID
		_, _, err = f.svc.RecordItemPublication(ctx(), person, in)
		require.ErrorIs(t, err, ErrChannelMoved, "the channel is the item's own")

		review := f.post(t, FormatShortPost, "x", ItemReview)
		_, _, err = f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{ItemID: review.ID, ChannelID: x.ID, PostURL: "https://x.com/me/status/1"})
		require.ErrorAs(t, err, &te, "only an approved post")

		video := f.post(t, FormatVideo, "x", ItemApproved)
		_, _, err = f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{ItemID: video.ID, ChannelID: x.ID, PostURL: "https://x.com/me/status/1"})
		require.ErrorAs(t, err, &ve, "only a short or long post")

		yt := f.post(t, FormatShortPost, "youtube", ItemApproved)
		_, _, err = f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{ItemID: yt.ID, ChannelID: f.channel(t, "youtube").ID, PostURL: "https://youtube.com/watch?v=1"})
		require.ErrorAs(t, err, &ve, "a channel with no compose network")
		assert.Equal(t, "channel_id", ve.Field)

		_, _, err = f.svc.RecordItemPublication(ctx(), Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}, good())
		require.ErrorIs(t, err, ErrNotFound, "another org's item")

		still, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: approved.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, still.Status)
		assert.Empty(t, still.PublishedURL)
		assert.Nil(t, still.LatestPublication)
	})

	t.Run("a post published on a channel is never recorded there twice", func(t *testing.T) {
		f := newFixture(t)
		it := f.post(t, FormatShortPost, "reddit", ItemApproved)
		reddit := f.channel(t, "reddit")
		in := RecordItemPublicationInput{ItemID: it.ID, ChannelID: reddit.ID, PostURL: "https://www.reddit.com/r/golang/comments/abc/t/"}
		it, _, err := f.svc.RecordItemPublication(ctx(), person, in)
		require.NoError(t, err)
		// A person walks it back to APPROVED: PUBLISHED -> PAUSED -> DRAFT -> APPROVED.
		for _, st := range []ItemStatus{ItemPaused, ItemDraft, ItemApproved} {
			it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(st)})
			require.NoError(t, err)
		}
		_, _, err = f.svc.RecordItemPublication(ctx(), person, in)
		require.ErrorIs(t, err, ErrPublicationLive)
		pubs, err := f.store.ListPublications(ctx(), orgA, it.ID, 0)
		require.NoError(t, err)
		assert.Len(t, pubs, 1)
	})
}
