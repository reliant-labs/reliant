// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pgBlogFixture(t *testing.T) (*service, Store, *fakeBlogHost, Blog) {
	t.Helper()
	st := NewStore(storetest.New(t).ORM)
	host := newFakeBlogHost()
	host.hostname = "blog.example.test"
	svc := New(Deps{Store: st, Gate: allowGate(orgA), BlogHost: host}).(*service)
	now := time.Now().UTC()
	for _, d := range DefaultChannels() {
		require.NoError(t, st.CreateChannel(ctx(), seededChannelRow(orgA, d, now)))
	}
	channels, err := st.ListChannels(ctx(), ChannelFilter{OrgID: orgA})
	require.NoError(t, err)
	var channel string
	for _, ch := range channels {
		if ch.Key == "blog" {
			channel = ch.ID
		}
	}
	blog, err := svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "Notes", ChannelID: channel})
	require.NoError(t, err)
	return svc, st, host, blog
}

func TestPGSaveBlogConflictRollsBackChannel(t *testing.T) {
	svc, st, _, blog := pgBlogFixture(t)
	channels, err := st.ListChannels(ctx(), ChannelFilter{OrgID: orgA})
	require.NoError(t, err)
	var manual *store.GtmChannel
	for _, ch := range channels {
		if ch.Mode == string(ChannelManual) {
			manual = ch
			break
		}
	}
	require.NotNil(t, manual)
	before := *manual
	_, err = svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "Rejected", ChannelID: manual.ID, ExpectedRevision: blog.Revision + 1})
	require.ErrorIs(t, err, ErrRevisionConflict)
	after, err := st.GetChannel(ctx(), orgA, manual.ID)
	require.NoError(t, err)
	assert.Equal(t, before, *after)
}

type blogBookkeepingStore struct {
	Store
	before func(context.Context)
	fail   error
}

func (s *blogBookkeepingStore) BumpBlogContent(ctx context.Context, org string, at time.Time) (int64, error) {
	if s.before != nil {
		s.before(ctx)
	}
	if s.fail != nil {
		return 0, s.fail
	}
	return s.Store.BumpBlogContent(ctx, org, at)
}

func pgBlogHold(t *testing.T, st Store, blog Blog) *store.GtmPublication {
	t.Helper()
	now := time.Now().UTC()
	item := &store.GtmItem{OrgID: orgA, Format: string(FormatLongPost), Title: "Post", BodyMd: "Approved body", ChannelID: &blog.ChannelID, Status: string(ItemApproved), Revision: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateItem(ctx(), item))
	url := "https://blog.example.test/post/"
	p := &store.GtmPublication{OrgID: orgA, ItemID: item.ID, ChannelID: blog.ChannelID, IntegrationKind: HostedBlogIntegration, ItemRevision: 1, ApprovalHash: hostedBlogHash(item.ID, 1, item.Title, item.BodyMd), ApprovedBy: person.UserID, Source: string(PublicationSourceHostedBlog), ExternalPostID: "post", PostURL: &url, HeldAt: now, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.HoldPublication(ctx(), p))
	require.NoError(t, st.SnapshotBlogPost(ctx(), p, item.Title, item.BodyMd))
	return p
}

func TestPGGoLiveBookkeepingRollsBack(t *testing.T) {
	svc, st, _, blog := pgBlogFixture(t)
	hold := pgBlogHold(t, st, blog)
	before, err := st.GetBlog(ctx(), orgA)
	require.NoError(t, err)
	injected := errors.New("bookkeeping failed")
	svc.store = &blogBookkeepingStore{Store: st, fail: injected}
	require.ErrorIs(t, svc.goLive(ctx(), orgA, []*store.GtmPublication{hold}), injected)
	pubs, err := st.ListPublications(ctx(), orgA, hold.ItemID, 0)
	require.NoError(t, err)
	require.Len(t, pubs, 1)
	assert.Equal(t, string(PublicationHeld), pubs[0].Status)
	item, err := st.GetItem(ctx(), orgA, hold.ItemID)
	require.NoError(t, err)
	assert.Equal(t, string(ItemApproved), item.Status)
	assert.Nil(t, item.PublishedURL)
	after, err := st.GetBlog(ctx(), orgA)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestPGGoLiveHostingFailurePersistsOnlyFailure(t *testing.T) {
	for code, refusal := range map[string]error{blogErrHeld: ErrBlogHeld, blogErrNeedsEmail: ErrBlogNeedsEmail} {
		t.Run(code, func(t *testing.T) {
			svc, st, host, blog := pgBlogFixture(t)
			hold := pgBlogHold(t, st, blog)
			due := time.Now().UTC()
			hold.PublishAt = &due // a refusal ends a scheduled hold too
			host.failWith = refusal
			require.ErrorIs(t, svc.goLive(ctx(), orgA, []*store.GtmPublication{hold}), refusal)
			pubs, err := st.ListPublications(ctx(), orgA, hold.ItemID, 0)
			require.NoError(t, err)
			require.Len(t, pubs, 1)
			assert.Equal(t, string(PublicationNotPublished), pubs[0].Status)
			assert.Equal(t, code, pubs[0].FailureCode)
			item, err := st.GetItem(ctx(), orgA, hold.ItemID)
			require.NoError(t, err)
			assert.Equal(t, string(ItemApproved), item.Status)
			row, err := st.GetBlog(ctx(), orgA)
			require.NoError(t, err)
			assert.Equal(t, code, row.LastPublishError)
		})
	}
}

func TestPGBlogPublishLockSettingsWaitsForGoLive(t *testing.T) {
	svc, st, host, blog := pgBlogFixture(t)
	hold := pgBlogHold(t, st, blog)
	reached, release := make(chan struct{}), make(chan struct{})
	svc.store = &blogBookkeepingStore{Store: st, before: func(context.Context) { close(reached); <-release }}
	first := make(chan error, 1)
	go func() { first <- svc.goLive(ctx(), orgA, []*store.GtmPublication{hold}) }()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("first publisher did not reach final bookkeeping")
	}
	// A second service uses the same real store, as another server would.
	secondSvc := New(Deps{Store: st, Gate: allowGate(orgA), BlogHost: host}).(*service)
	second := make(chan error, 1)
	go func() {
		_, err := secondSvc.SaveBlog(ctx(), person, SaveBlogInput{Title: "New settings", ChannelID: blog.ChannelID, ExpectedRevision: blog.Revision})
		second <- err
	}()
	pg := st.(pgStore)
	// Prove the second connection is actually waiting on the advisory lock,
	// rather than relying on scheduler timing or a sleep.
	blocked := assert.Eventually(t, func() bool {
		var n int
		err := pg.db.QueryRow(ctx(), `SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND classid::bigint = ((hashtextextended($1, 0) >> 32) & 4294967295)
			AND objid::bigint = (hashtextextended($1, 0) & 4294967295)`, "gtm-blog:"+orgA).Scan(&n)
		return err == nil && n > 0
	}, 5*time.Second, time.Millisecond)
	if blocked {
		assert.Equal(t, 2, host.calls, "settings must not replace before goLive bookkeeping")
	}
	close(release)
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	assert.Equal(t, 3, host.calls)
	assert.Contains(t, host.sites[orgA]["post/index.html"], "Approved body", "settings renders the committed publication")
	row, err := st.GetBlog(ctx(), orgA)
	require.NoError(t, err)
	assert.Equal(t, row.ContentVersion, row.PublishedVersion)
}
