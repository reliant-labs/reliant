package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlogUnsupportedBeforeSetup(t *testing.T) {
	f, host := blogFixture(t)
	host.probeErr = ErrBlogUnavailable
	status, err := f.svc.GetBlog(ctx(), person)
	require.NoError(t, err)
	assert.False(t, status.Available)
	_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "No", ChannelID: f.channel(t, "blog").ID})
	require.ErrorIs(t, err, ErrBlogUnavailable)
	_, err = f.store.GetBlog(ctx(), orgA)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Zero(t, host.calls)
}

func TestScheduledBlogRetriesOutage(t *testing.T) {
	f, host := blogFixture(t)
	setUpBlog(t, f, host)
	it := f.post(t, FormatLongPost, "blog", ItemScheduled)
	_, approval, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
	require.NoError(t, err)
	f.advance(25 * time.Hour)
	host.failWith = errors.New("temporary outage")
	run, err := f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	assert.Equal(t, blogErrFailed, run.PublishError)
	item, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
	require.NoError(t, err)
	require.NotNil(t, item.LatestPublication)
	assert.Equal(t, approval.ID, item.LatestPublication.ID)
	assert.Equal(t, PublicationHeld, item.LatestPublication.Status)
	host.failWith = nil
	run, err = f.svc.RunBlogPublisher(ctx(), agent)
	require.NoError(t, err)
	require.Len(t, run.Published, 1)
	assert.Contains(t, host.sites[orgA], "item/index.html")
}

// Inject the edit after due validation but before the renderer reads its posts.
type editBeforeBlogRender struct {
	Store
	edit func()
}

func (s *editBeforeBlogRender) ListBlogPosts(ctx context.Context, org string, also []string) ([]BlogPost, error) {
	if len(also) > 0 && s.edit != nil {
		s.edit()
		s.edit = nil
	}
	return s.Store.ListBlogPosts(ctx, org, also)
}

func TestBlogRendersOnlyApprovedSnapshot(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(map[bool]string{false: "after publication", true: "after scheduled validation"}[scheduled], func(t *testing.T) {
			f, host := blogFixture(t)
			setUpBlog(t, f, host)
			status := ItemApproved
			if scheduled {
				status = ItemScheduled
			}
			it := f.post(t, FormatLongPost, "blog", status)
			_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
			require.NoError(t, err)
			edit := func() {
				f.store.items[it.ID].Title = "UNAPPROVED TITLE"
				f.store.items[it.ID].BodyMd = "UNAPPROVED BODY"
			}
			if scheduled {
				f.advance(25 * time.Hour)
				svc := f.svc.(*service)
				svc.store = &editBeforeBlogRender{Store: f.store, edit: edit}
				run, err := f.svc.RunBlogPublisher(ctx(), agent)
				require.NoError(t, err)
				require.Len(t, run.Published, 1)
			} else {
				edit()
				blog, err := f.store.GetBlog(ctx(), orgA)
				require.NoError(t, err)
				_, err = f.svc.SaveBlog(ctx(), person, SaveBlogInput{Title: "New settings", ChannelID: *blog.ChannelID, ExpectedRevision: blog.Revision})
				require.NoError(t, err)
			}
			page := host.sites[orgA]["item/index.html"]
			require.NotEmpty(t, page)
			assert.NotContains(t, page, "UNAPPROVED")
			assert.Contains(t, page, it.Title)
		})
	}
}
