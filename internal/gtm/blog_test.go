// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBlogHost is control-plane's StaticSiteInternalService: it keeps the
// last site published per org and answers its address once minted.
type fakeBlogHost struct {
	sites    map[string]map[string]string // org -> path -> body
	hostname string
	custom   string
	failWith error
	probeErr error
	calls    int
}

func newFakeBlogHost() *fakeBlogHost { return &fakeBlogHost{sites: map[string]map[string]string{}} }

func (h *fakeBlogHost) Publish(_ context.Context, orgID string, tgz []byte) (BlogSite, bool, error) {
	h.calls++
	if h.failWith != nil {
		return BlogSite{}, false, h.failWith
	}
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return BlogSite{}, false, err
	}
	tr := tar.NewReader(gz)
	files := map[string]string{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return BlogSite{}, false, err
		}
		b, _ := io.ReadAll(tr)
		files[hdr.Name] = string(b)
	}
	h.sites[orgID] = files
	return h.site(), false, nil
}

func (h *fakeBlogHost) site() BlogSite {
	return BlogSite{Project: "gtm-blog", Environment: "prod", EnvironmentID: "env-1", ReleaseDigest: "sha256:abc", Hostname: h.hostname, CustomDomain: h.custom}
}

func (h *fakeBlogHost) Site(_ context.Context, orgID string) (BlogSite, error) {
	if h.probeErr != nil {
		return BlogSite{}, h.probeErr
	}
	if _, ok := h.sites[orgID]; !ok {
		return BlogSite{}, ErrNotFound
	}
	return h.site(), nil
}

// blogFixture is newFixture's with a blog host.
func blogFixture(t *testing.T) (*fixture, *fakeBlogHost) {
	t.Helper()
	f := newFixture(t)
	host := newFakeBlogHost()
	f.svc = New(Deps{
		Store: f.store, Gate: allowGate(orgA, orgB),
		Clock:       &MockClock{NowFunc: func() time.Time { return f.now }},
		Connections: f.conns, BlogHost: host,
	})
	return f, host
}

// setUp sets the blog up on the seeded blog channel and lets the platform
// mint its address.
func setUpBlog(t *testing.T, f *fixture, host *fakeBlogHost) Blog {
	t.Helper()
	b, err := f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "Acme Notes", Description: "What we build", Author: "Ada", ChannelID: f.channel(t, "blog").ID})
	require.NoError(t, err)
	host.hostname = "brave-otter.sites.reliantlabs.dev"
	st, err := f.svc.GetBlog(ctx(), person)
	require.NoError(t, err)
	require.NotNil(t, st.Blog)
	require.Equal(t, "https://brave-otter.sites.reliantlabs.dev", st.Blog.URL)
	assert.True(t, st.Blog.Stale, "its absolute links still name no address")
	return b
}

func TestSaveBlog(t *testing.T) {
	t.Run("a person sets it up: the channel publishes to it and the empty site goes out", func(t *testing.T) {
		f, host := blogFixture(t)
		_, err := f.svc.SaveBlog(ctx(), agent, SaveBlogInput{Title: "T", ChannelID: f.channel(t, "blog").ID})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)

		st, err := f.svc.GetBlog(ctx(), person)
		require.NoError(t, err)
		assert.True(t, st.Available)
		assert.Nil(t, st.Blog)

		b, err := f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "Acme Notes", ChannelID: f.channel(t, "blog").ID})
		require.NoError(t, err)
		assert.Equal(t, "Acme Notes", b.Title)
		assert.Equal(t, "gtm-blog", b.SiteProject)
		assert.False(t, b.Stale)
		assert.Equal(t, 1, host.calls)
		assert.Contains(t, host.sites[orgA]["index.html"], "No posts yet.")

		ch := f.channel(t, "blog")
		assert.Equal(t, ChannelIntegrated, ch.Mode)
		assert.Equal(t, HostedBlogIntegration, ch.IntegrationKind)
		assert.Equal(t, ConnectionConnected, ch.ConnectionState, "the platform's blog needs no one's connection")

		_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "Again", ChannelID: ch.ID})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "a second setup is a conflict")
		b2, err := f.svc.SaveBlog(ctx(), person, SaveBlogInput{ExpectedRevision: b.Revision, Title: "Renamed", ChannelID: ch.ID})
		require.NoError(t, err)
		assert.Equal(t, "Renamed", b2.Title)
		assert.Contains(t, host.sites[orgA]["index.html"], "Renamed", "an edit publishes again")
	})

	t.Run("no host: unavailable", func(t *testing.T) {
		f := newFixture(t)
		st, err := f.svc.GetBlog(ctx(), person)
		require.NoError(t, err)
		assert.False(t, st.Available)
		_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "T", ChannelID: f.channel(t, "blog").ID})
		assert.ErrorIs(t, err, ErrBlogUnavailable)
	})

	t.Run("a channel integrated elsewhere is refused", func(t *testing.T) {
		f, _ := blogFixture(t)
		_, err := f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "T", ChannelID: f.channel(t, "email").ID})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
	})
}

func TestPublishItemToBlog(t *testing.T) {
	t.Run("a person's press puts an approved long post on the blog", func(t *testing.T) {
		f, host := blogFixture(t)
		setUpBlog(t, f, host)
		it := f.post(t, FormatLongPost, "blog", ItemApproved)

		_, _, _, err := f.svc.PublishItemToBlog(ctx(), agent, PublishItemToBlogInput{ItemID: it.ID})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po, "an agent never presses")

		got, pub, blog, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID, ExpectedRevision: ptr(it.Revision)})
		require.NoError(t, err)
		url := "https://brave-otter.sites.reliantlabs.dev/item/"
		assert.Equal(t, ItemPublished, got.Status)
		assert.Equal(t, url, got.PublishedURL)
		assert.Equal(t, PublicationPublished, pub.Status)
		assert.Equal(t, PublicationSourceHostedBlog, pub.Source)
		assert.Equal(t, HostedBlogIntegration, pub.IntegrationKind)
		assert.Equal(t, "item", pub.ExternalPostID)
		assert.Equal(t, url, pub.PostURL)
		assert.Equal(t, hostedBlogHash(it.ID, it.Revision, it.Title, it.BodyMD), pub.ApprovalHash)
		assert.Equal(t, person.UserID, pub.ApprovedBy)
		assert.Equal(t, int32(1), blog.PostCount)
		assert.False(t, blog.Stale, "the site shows exactly what the database does")

		site := host.sites[orgA]
		require.Contains(t, site, "item/index.html")
		assert.Contains(t, site["item/index.html"], `<link rel="canonical" href="`+url+`">`)
		assert.Contains(t, site["feed.xml"], url)
		assert.Contains(t, site["index.html"], `href="item/"`)

		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		var te *TransitionError
		require.ErrorAs(t, err, &te, "a PUBLISHED item is not pressed again")

		// A second post of the same title gets its own address.
		it2 := f.post(t, FormatLongPost, "blog", ItemApproved)
		_, pub2, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it2.ID})
		require.NoError(t, err)
		assert.Equal(t, "item-2", pub2.ExternalPostID)
	})

	t.Run("refusals", func(t *testing.T) {
		f, host := blogFixture(t)
		it := f.post(t, FormatLongPost, "blog", ItemApproved)
		_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		assert.ErrorIs(t, err, ErrNoBlog)

		_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "T", ChannelID: f.channel(t, "blog").ID})
		require.NoError(t, err)
		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		assert.ErrorIs(t, err, ErrBlogNoAddress, "before the platform minted an address")

		host.hostname = "brave-otter.sites.reliantlabs.dev"
		short := f.post(t, FormatShortPost, "blog", ItemApproved)
		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: short.ID})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve, "only a long post")
		review := f.post(t, FormatLongPost, "blog", ItemReview)
		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: review.ID})
		var te *TransitionError
		require.ErrorAs(t, err, &te, "only an approved post")
		elsewhere := f.post(t, FormatLongPost, "linkedin", ItemApproved)
		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: elsewhere.ID})
		require.ErrorAs(t, err, &ve, "only a post on the blog's channel")
	})

	t.Run("a site the org's hosting holds publishes nothing", func(t *testing.T) {
		f, host := blogFixture(t)
		setUpBlog(t, f, host)
		it := f.post(t, FormatLongPost, "blog", ItemApproved)
		host.failWith = ErrBlogHeld
		_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		require.ErrorIs(t, err, ErrBlogHeld)
		read, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, read.Status)
		require.NotNil(t, read.LatestPublication)
		assert.Equal(t, PublicationNotPublished, read.LatestPublication.Status)
		assert.Equal(t, blogErrHeld, read.LatestPublication.FailureCode)
		st, err := f.svc.GetBlog(ctx(), person)
		require.NoError(t, err)
		assert.Equal(t, blogErrHeld, st.Blog.LastPublishError)

		host.failWith = nil
		_, pub, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		require.NoError(t, err, "pressing again retries")
		assert.Equal(t, PublicationPublished, pub.Status)
	})
}

// D6: a press on a post scheduled for later approves it now; the blog
// publisher puts it on the blog at its time, and only as approved.
func TestScheduledBlogPost(t *testing.T) {
	f, host := blogFixture(t)
	setUpBlog(t, f, host)
	it := f.post(t, FormatLongPost, "blog", ItemScheduled) // scheduled a day out
	got, pub, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	assert.Equal(t, ItemScheduled, got.Status, "not live yet")
	assert.Equal(t, PublicationHeld, pub.Status)
	require.NotNil(t, pub.PublishAt)
	assert.NotContains(t, host.sites[orgA], "item/index.html")

	run, err := f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	assert.Empty(t, run.Published, "before its time")
	assert.Empty(t, run.Ready, "a held post waits for no press")

	f.advance(25 * time.Hour)
	run, err = f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	require.Len(t, run.Published, 1)
	assert.True(t, run.Republished)
	assert.Contains(t, host.sites[orgA], "item/index.html")
	read, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
	require.NoError(t, err)
	assert.Equal(t, ItemPublished, read.Status)

	t.Run("a held post whose text changed is released, never published", func(t *testing.T) {
		it2 := f.post(t, FormatLongPost, "blog", ItemScheduled)
		later := f.now.Add(24 * time.Hour)
		f.store.items[it2.ID].ScheduledAt = &later
		_, held, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it2.ID})
		require.NoError(t, err)
		require.Equal(t, PublicationHeld, held.Status)
		f.store.items[it2.ID].BodyMd = "Changed after the press."
		f.advance(25 * time.Hour)
		run, err := f.svc.RunBlogPublisher(ctx(), agent)
		require.NoError(t, err)
		assert.Empty(t, run.Published)
		require.Len(t, run.Released, 1)
		assert.Equal(t, PublicationNotPublished, PublicationStatus(f.store.pubs[held.ID].Status))
		assert.Equal(t, blogErrChanged, f.store.pubs[held.ID].FailureCode)
		assert.NotContains(t, host.sites[orgA]["index.html"], it2.ID)
	})
}

func TestUnpublishItemFromBlog(t *testing.T) {
	f, host := blogFixture(t)
	setUpBlog(t, f, host)
	it := f.post(t, FormatLongPost, "blog", ItemApproved)
	_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	require.Contains(t, host.sites[orgA], "item/index.html")

	_, _, _, err = f.svc.UnpublishItemFromBlog(ctx(), agent, it.ID)
	var po *PersonOnlyError
	require.ErrorAs(t, err, &po)

	got, pub, blog, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
	require.NoError(t, err)
	assert.Equal(t, ItemApproved, got.Status)
	assert.Empty(t, got.PublishedURL)
	assert.Equal(t, PublicationWithdrawn, pub.Status)
	assert.Equal(t, int32(0), blog.PostCount)
	assert.False(t, blog.Stale)
	assert.NotContains(t, host.sites[orgA], "item/index.html")

	_, _, _, err = f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
	assert.ErrorIs(t, err, ErrNotOnBlog)

	// Withdrawn, it can go on the blog again, at its old address.
	_, again, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	assert.Equal(t, "item", again.ExternalPostID)

	t.Run("without the owner's email the post stays online, and the blog says so until a run repairs it", func(t *testing.T) {
		host.failWith = ErrBlogNeedsEmail
		_, pub, blog, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
		require.NoError(t, err, "the withdrawal stands")
		assert.Equal(t, PublicationWithdrawn, pub.Status)
		assert.True(t, blog.Stale)
		assert.Equal(t, blogErrNeedsEmail, blog.LastPublishError)
		assert.Contains(t, host.sites[orgA], "item/index.html", "still online")
		run, err := f.svc.RunBlogPublisher(ctx(), agent)
		require.NoError(t, err)
		assert.False(t, run.Republished)
		assert.Equal(t, blogErrNeedsEmail, run.PublishError)
		host.failWith = nil
		run, err = f.svc.RunBlogPublisher(ctx(), agent)
		require.NoError(t, err)
		assert.True(t, run.Republished)
		assert.NotContains(t, host.sites[orgA], "item/index.html")
		_, _, _, err = f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		require.NoError(t, err)
	})
	t.Run("a site that fails to republish leaves the blog stale, and the next run repairs it", func(t *testing.T) {
		host.failWith = errors.New("platform down")
		_, _, blog, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
		require.NoError(t, err, "the withdrawal stands")
		assert.True(t, blog.Stale)
		assert.Equal(t, blogErrFailed, blog.LastPublishError)
		host.failWith = nil
		run, err := f.svc.RunBlogPublisher(ctx(), agent)
		require.NoError(t, err)
		assert.True(t, run.Republished)
		assert.NotContains(t, host.sites[orgA], "item/index.html")
	})
}

// The web tells that a post taken off is still online from what the reads
// answer (stillOnBlog, components/Gtm/shared/lifecycle.ts): going live and the
// take-off write the item once each, and the blog's last publish is older than
// the take-off until a publish without the post goes live. Saving the blog's
// settings is such a publish.
func TestTheReadsTellAPostThatIsStillOnline(t *testing.T) {
	f, host := blogFixture(t)
	blog := setUpBlog(t, f, host)
	it := f.post(t, FormatLongPost, "blog", ItemApproved)
	_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	f.advance(time.Hour)
	host.failWith = ErrBlogNeedsEmail
	off, pub, behind, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
	require.NoError(t, err)
	assert.Equal(t, pub.ItemRevision+2, off.Revision)
	assert.NotNil(t, pub.PublishedAt)
	assert.True(t, behind.Stale)
	require.NotNil(t, behind.LastPublishedAt)
	assert.True(t, behind.LastPublishedAt.Before(off.UpdatedAt))

	f.advance(time.Hour)
	host.failWith = nil
	saved, err := f.svc.SaveBlog(ctx(), person, SaveBlogInput{ExpectedRevision: behind.Revision, Title: blog.Title, ChannelID: blog.ChannelID})
	require.NoError(t, err)
	assert.False(t, saved.Stale)
	assert.False(t, saved.LastPublishedAt.Before(off.UpdatedAt))
	assert.NotContains(t, host.sites[orgA], "item/index.html")
}

// A post that was paused, or paused and edited, while it was live is still on
// the site: taking it off leaves the blog behind until a publish without it.
func TestAPostPausedWhileLiveComesOffTheBlog(t *testing.T) {
	for name, status := range map[string]ItemStatus{"paused": ItemPaused, "paused, then edited": ItemDraft} {
		for repair, publish := range map[string]func(*testing.T, *fixture){
			"publisher": func(t *testing.T, f *fixture) {
				run, err := f.svc.RunBlogPublisher(ctx(), agent)
				require.NoError(t, err)
				assert.True(t, run.Republished)
			},
			"save": func(t *testing.T, f *fixture) {
				st, err := f.svc.GetBlog(ctx(), person)
				require.NoError(t, err)
				_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{ExpectedRevision: st.Blog.Revision, Title: st.Blog.Title, ChannelID: st.Blog.ChannelID})
				require.NoError(t, err)
			},
		} {
			t.Run(name+"/"+repair, func(t *testing.T) {
				f, host := blogFixture(t)
				blog := setUpBlog(t, f, host)
				it := f.post(t, FormatLongPost, "blog", ItemApproved)
				live, pub, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
				require.NoError(t, err)
				paused, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: live.Revision, Status: ptr(ItemPaused)})
				require.NoError(t, err)
				if status == ItemDraft {
					_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: paused.Revision, Status: ptr(ItemDraft), BodyMD: ptr("Another text")})
					require.NoError(t, err)
				}
				// The settings were saved since, which publishes the post again.
				f.advance(time.Hour)
				_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{ExpectedRevision: blog.Revision, Title: blog.Title, ChannelID: blog.ChannelID})
				require.NoError(t, err)
				require.Contains(t, host.sites[orgA], "item/index.html")

				f.advance(time.Hour)
				host.failWith = ErrBlogNeedsEmail
				off, gone, behind, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
				require.NoError(t, err)
				assert.Equal(t, status, off.Status)
				assert.Empty(t, off.PublishedURL)
				assert.Equal(t, PublicationWithdrawn, gone.Status)
				assert.Contains(t, host.sites[orgA], "item/index.html", "still online")
				// What the web app says "may still be online" by.
				assert.True(t, behind.Stale)
				assert.True(t, behind.LastPublishedAt.Before(off.UpdatedAt))
				assert.Greater(t, off.Revision, pub.ItemRevision+2)

				f.advance(time.Hour)
				host.failWith = nil
				publish(t, f)
				assert.NotContains(t, host.sites[orgA], "item/index.html")
				st, err := f.svc.GetBlog(ctx(), person)
				require.NoError(t, err)
				assert.False(t, st.Blog.Stale)
			})
		}
	}
}

// A hold that never went live is on no page: cancelling it leaves the blog and
// the item as they were.
func TestCancellingAHoldDoesNotMarkTheBlog(t *testing.T) {
	f, host := blogFixture(t)
	setUpBlog(t, f, host)
	_, err := f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	it := f.post(t, FormatLongPost, "blog", ItemApproved)
	it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemScheduled), ScheduledAt: ptr(f.now.Add(24 * time.Hour))})
	require.NoError(t, err)
	_, held, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	require.Equal(t, PublicationHeld, held.Status)
	host.failWith = ErrBlogNeedsEmail
	off, _, blog, err := f.svc.UnpublishItemFromBlog(ctx(), person, it.ID)
	require.NoError(t, err)
	assert.False(t, blog.Stale)
	assert.Equal(t, it.Revision, off.Revision)
}

func TestRunBlogPublisherListsPostsWaitingForAPress(t *testing.T) {
	f, host := blogFixture(t)
	_, err := f.svc.RunBlogPublisher(ctx(), agent)
	assert.ErrorIs(t, err, ErrNoBlog)
	setUpBlog(t, f, host)
	waiting := f.post(t, FormatLongPost, "blog", ItemApproved)
	f.post(t, FormatLongPost, "blog", ItemReview)
	f.post(t, FormatLongPost, "linkedin", ItemApproved)
	run, err := f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	require.Len(t, run.Ready, 1)
	assert.Equal(t, waiting.ID, run.Ready[0].ItemID)
	assert.True(t, run.Republished, "the blog was stale once its address was minted")
	assert.Equal(t, "https://brave-otter.sites.reliantlabs.dev", run.URL)
	assert.Contains(t, host.sites[orgA]["index.html"], `<link rel="canonical" href="https://brave-otter.sites.reliantlabs.dev/">`)
}

func TestHostedBlogHash(t *testing.T) {
	base := hostedBlogHash("it1", 3, "Title", "Body")
	assert.Len(t, base, 64)
	assert.NotEqual(t, base, hostedBlogHash("it1", 3, "TitleB", "ody"))
	assert.NotEqual(t, base, composeHash("it1", 3, "", "Title", "Body"))
}
