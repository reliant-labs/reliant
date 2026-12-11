// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The hosted blog over a migrated Postgres: the blog row, its two versions
// (published never passes content), a HOSTED_BLOG publication with no
// connection, one live post per slug, the due holds, a withdrawal, and the
// posts waiting for a press.
func TestPGStoreBlog(t *testing.T) {
	testBlogStore(t, NewStore(storetest.New(t).ORM))
}

func TestFakeStoreBlog(t *testing.T) {
	testBlogStore(t, newFakeStore())
}

func testBlogStore(t *testing.T, st Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	var blogCh *store.GtmChannel
	for _, d := range DefaultChannels() {
		if d.Key == "blog" {
			blogCh = seededChannelRow(orgA, d, now)
		}
	}
	kind := HostedBlogIntegration
	blogCh.Mode, blogCh.IntegrationKind, blogCh.ManualInstructionsMd = string(ChannelIntegrated), &kind, ""
	require.NoError(t, st.CreateChannel(ctx, blogCh))

	_, err := st.GetBlog(ctx, orgA)
	require.ErrorIs(t, err, ErrNotFound)
	row := &store.GtmBlog{ID: "blog-a", OrgID: orgA, Title: "Acme", ChannelID: &blogCh.ID, ContentVersion: 1, Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateBlog(ctx, row))
	dup := *row
	dup.ID = "blog-a2"
	require.ErrorIs(t, st.CreateBlog(ctx, &dup), ErrRevisionConflict, "one blog per org")

	row.Title, row.ContentVersion = "Acme Notes", 2
	require.NoError(t, st.UpdateBlog(ctx, row, 1))
	require.ErrorIs(t, st.UpdateBlog(ctx, row, 1), ErrRevisionConflict)
	v, err := st.BumpBlogContent(ctx, orgA, now)
	require.NoError(t, err)
	assert.Equal(t, int64(3), v)
	require.NoError(t, st.RecordBlogPublish(ctx, orgA, 9, BlogSite{Project: "gtm-blog", Environment: "prod", EnvironmentID: "env-1", ReleaseDigest: "sha256:abc"}, now))
	got, err := st.GetBlog(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, "Acme Notes", got.Title)
	assert.Equal(t, int64(3), got.PublishedVersion, "never past the content")
	assert.Equal(t, "gtm-blog", got.SiteProject)
	require.NoError(t, st.RecordBlogPublishError(ctx, orgA, "hosting_held", now))
	changed, err := st.SetBlogAddress(ctx, orgA, BlogSite{Hostname: "brave-otter.sites.reliantlabs.dev"}, now)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = st.SetBlogAddress(ctx, orgA, BlogSite{Hostname: "brave-otter.sites.reliantlabs.dev"}, now)
	require.NoError(t, err)
	assert.False(t, changed)
	got, err = st.GetBlog(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, "hosting_held", got.LastPublishError)
	assert.Equal(t, int64(4), got.ContentVersion, "a new address moves the content on")

	item := func(title string, status ItemStatus) *store.GtmItem {
		r := &store.GtmItem{OrgID: orgA, Format: string(FormatLongPost), Title: title, BodyMd: "Body of " + title, ChannelID: &blogCh.ID,
			Status: string(status), Revision: 1, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateItem(ctx, r))
		return r
	}
	a, b, c := item("A", ItemApproved), item("B", ItemApproved), item("C", ItemApproved)
	item("D", ItemReview)
	hold := func(it *store.GtmItem, slug string, at *time.Time) *store.GtmPublication {
		url := "https://brave-otter.sites.reliantlabs.dev/" + slug + "/"
		p := &store.GtmPublication{OrgID: orgA, ItemID: it.ID, ChannelID: blogCh.ID, IntegrationKind: HostedBlogIntegration,
			ItemRevision: 1, ApprovalHash: "h-" + slug, ApprovedBy: "u", Source: string(PublicationSourceHostedBlog),
			ExternalPostID: slug, PostURL: &url, PublishAt: at, HeldAt: now, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.HoldPublication(ctx, p), "a hosted blog post needs no connection")
		require.NoError(t, st.SnapshotBlogPost(ctx, p, it.Title, it.BodyMd))
		return p
	}
	pa := hold(a, "a", nil)
	require.NoError(t, st.RecordPublished(ctx, orgA, pa.ID, pa.ApprovalHash, PublicationRecord{ExternalPostID: "a", PostURL: *pa.PostURL, At: now}))
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	pb := hold(b, "b", &past)
	hold(c, "c", &future)

	taken, err := st.BlogSlugTaken(ctx, orgA, "a")
	require.NoError(t, err)
	assert.True(t, taken)
	taken, err = st.BlogSlugTaken(ctx, orgA, "z")
	require.NoError(t, err)
	assert.False(t, taken)

	posts, err := st.ListBlogPosts(ctx, orgA, nil)
	require.NoError(t, err)
	require.Len(t, posts, 1, "only the PUBLISHED")
	assert.Equal(t, "a", posts[0].Slug)
	assert.Equal(t, "Body of A", posts[0].BodyMD)
	posts, err = st.ListBlogPosts(ctx, orgA, []string{pb.ID})
	require.NoError(t, err)
	assert.Len(t, posts, 2, "and the held ones named")

	due, err := st.ListDueBlogHolds(ctx, orgA, now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, pb.ID, due[0].ID)

	ready, err := st.ListBlogReady(ctx, orgA, blogCh.ID, 10)
	require.NoError(t, err)
	assert.Empty(t, ready, "every approved post is live or held")

	require.NoError(t, st.WithdrawPublication(ctx, orgA, pa.ID, now))
	require.ErrorIs(t, st.WithdrawPublication(ctx, orgA, pa.ID, now), ErrRevisionConflict)
	ready, err = st.ListBlogReady(ctx, orgA, blogCh.ID, 10)
	require.NoError(t, err)
	require.Len(t, ready, 1)
	assert.Equal(t, a.ID, ready[0].ItemID, "withdrawn, it waits for a press again")
	taken, err = st.BlogSlugTaken(ctx, orgA, "a")
	require.NoError(t, err)
	assert.False(t, taken, "a withdrawn post frees its address")
}
