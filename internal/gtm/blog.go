// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/gtm/blogsite"
	"github.com/reliant-labs/reliant/internal/store"
)

// The org's hosted blog (research/gtm/phase4/design-repo-free-gtm.md §2.4).
//
// A post goes on the blog only by a person's press (PublishItemToBlog), which
// records a HOSTED_BLOG publication binding the approved text's hash. The
// site is rendered whole from the PUBLISHED ones (blogsite) and published
// through the BlogHost (control-plane), so the database is the source of
// truth and the site its projection: gtm_blogs.content_version counts what
// the site should show, published_version what it does, and any publish
// renders the current content, so a publish that failed is repaired by the
// next one (the blog publisher workflow republishes a stale blog).

// hostedBlogHashVersion versions hostedBlogHash's input.
const hostedBlogHashVersion = "gtm-hosted-blog-v1"

// hostedBlogHash is the approval hash of a press: the item, its revision and
// the exact text that goes on the blog.
func hostedBlogHash(itemID string, revision int32, title, body string) string {
	h := sha256.New()
	for _, s := range []string{hostedBlogHashVersion, itemID, strconv.FormatInt(int64(revision), 10), title, body} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// blogPublishAttempts bounds publishSite's convergence: a publish that lost
// a race with another renders again, at most this many times.
const blogPublishAttempts = 3

// Fixed failure codes a publish records (never provider text).
const (
	blogErrHeld        = "hosting_held"
	blogErrNeedsEmail  = "owner_email_required"
	blogErrUnavailable = "hosting_unavailable"
	blogErrRender      = "render_failed"
	blogErrFailed      = "publish_failed"
	blogErrChanged     = "changed_since_approval"
	// blogErrUnfinished is a held post whose text still has a drafting
	// template's review notes or placeholders (UnfinishedMarkers): a hold
	// pressed before the guard existed.
	blogErrUnfinished = "unfinished_draft"
)

func blogURL(r *store.GtmBlog) string {
	switch {
	case r.CustomDomain != "":
		return "https://" + r.CustomDomain
	case r.Hostname != "":
		return "https://" + r.Hostname
	}
	return ""
}

func (s *service) blogFromRow(ctx context.Context, r *store.GtmBlog) Blog {
	b := Blog{
		ID: r.ID, Title: r.Title, Description: r.Description, Author: r.Author, ChannelID: deref(r.ChannelID),
		URL: blogURL(r), Hostname: r.Hostname, CustomDomain: r.CustomDomain, SiteProject: r.SiteProject,
		LastPublishError: r.LastPublishError, LastPublishedAt: r.LastPublishedAt,
		Stale: r.PublishedVersion < r.ContentVersion, Revision: r.Revision,
	}
	if posts, err := s.store.ListBlogPosts(ctx, r.OrgID, nil); err == nil {
		b.PostCount = int32(len(posts)) //nolint:gosec // a blog's posts are far below 2^31
	}
	return b
}

// GetBlog returns the org's blog. When the platform has minted the blog's
// address (or a custom domain went live) since it was last read, the address
// is recorded, and the blog is marked stale so the next publish renders its
// absolute links (canonical, feed, sitemap) on it.
func (s *service) GetBlog(ctx context.Context, actor Actor) (BlogStatus, error) {
	if err := s.admit(ctx, actor); err != nil {
		return BlogStatus{}, err
	}
	supported, err := s.blogHostingAvailable(ctx, actor.OrgID)
	if err != nil {
		return BlogStatus{}, err
	}
	out := BlogStatus{Available: supported}
	row, err := s.store.GetBlog(ctx, actor.OrgID)
	if errors.Is(err, ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return BlogStatus{}, err
	}
	row = s.refreshBlogAddress(ctx, row)
	b := s.blogFromRow(ctx, row)
	out.Blog = &b
	return out, nil
}

// refreshBlogAddress records the blog's hostname and live custom domain as
// the platform reports them now, and answers the blog as stored after. A
// change marks the blog stale (its absolute links name the old address). A
// read that fails changes nothing.
func (s *service) refreshBlogAddress(ctx context.Context, row *store.GtmBlog) *store.GtmBlog {
	if s.blogHost == nil || row.SiteEnvironmentID == "" {
		return row
	}
	site, err := s.blogHost.Site(ctx, row.OrgID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			s.log.DebugContext(ctx, "gtm: blog address not read", "org_id", row.OrgID, "error", err)
		}
		return row
	}
	if changed, err := s.store.SetBlogAddress(ctx, row.OrgID, site, s.now()); err == nil && changed {
		if fresh, err := s.store.GetBlog(ctx, row.OrgID); err == nil {
			return fresh
		}
	}
	return row
}

// SaveBlog sets the blog up or edits it, makes its channel publish to it,
// and publishes the site again (on setup, the first, empty one, which is how
// the platform mints the blog's address). A publish that does not go live
// leaves the settings saved and records why.
// Site is a read-only capability probe even before the org has created a site.
func (s *service) blogHostingAvailable(ctx context.Context, orgID string) (bool, error) {
	if s.blogHost == nil {
		return false, nil
	}
	_, err := s.blogHost.Site(ctx, orgID)
	switch {
	case errors.Is(err, ErrBlogUnavailable):
		return false, nil
	case err == nil, errors.Is(err, ErrNotFound):
		return true, nil
	default:
		return false, err
	}
}

func (s *service) SaveBlog(ctx context.Context, actor Actor, in SaveBlogInput) (Blog, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Blog{}, err
	}
	if !actor.Person() {
		return Blog{}, personOnly("set up or edit the blog")
	}
	supported, probeErr := s.blogHostingAvailable(ctx, actor.OrgID)
	if probeErr != nil {
		return Blog{}, probeErr
	}
	if !supported {
		return Blog{}, ErrBlogUnavailable
	}
	if locked, _ := ctx.Value(blogPublishLockKey{}).(string); locked != actor.OrgID {
		var blog Blog
		err := s.withBlogPublishLock(ctx, actor.OrgID, func(ctx context.Context) error {
			var err error
			blog, err = s.SaveBlog(ctx, actor, in)
			return err
		})
		return blog, err
	}
	in.Title, in.Description, in.Author = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description), strings.TrimSpace(in.Author)
	if err := firstErr(
		checkID("channel_id", in.ChannelID),
		checkLen("title", in.Title, 1, 120),
		checkLen("description", in.Description, 0, 500),
		checkLen("author", in.Author, 0, 120),
	); err != nil {
		return Blog{}, err
	}
	now := s.now()
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		ch, err := s.store.GetChannel(ctx, actor.OrgID, in.ChannelID)
		if err != nil {
			return s.notFound(ctx, err, "channel", in.ChannelID)
		}
		if ChannelMode(ch.Mode) == ChannelIntegrated && deref(ch.IntegrationKind) != HostedBlogIntegration {
			return invalid("channel_id", "the channel already publishes through "+deref(ch.IntegrationKind)+"; pick a manual channel, such as blog")
		}
		if ChannelMode(ch.Mode) != ChannelIntegrated {
			expected := ch.Revision
			kind := HostedBlogIntegration
			ch.Mode, ch.IntegrationKind, ch.ConnectionID, ch.ManualInstructionsMd = string(ChannelIntegrated), &kind, nil, ""
			ch.UpdatedAt = now
			if err := s.store.UpdateChannel(ctx, ch, expected); err != nil {
				return err
			}
		}
		row, err := s.store.GetBlog(ctx, actor.OrgID)
		switch {
		case errors.Is(err, ErrNotFound):
			if in.ExpectedRevision != 0 {
				return s.notFound(ctx, ErrNotFound, "blog", "")
			}
			return s.store.CreateBlog(ctx, &store.GtmBlog{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Title: in.Title, Description: in.Description, Author: in.Author,
				ChannelID: &in.ChannelID, ContentVersion: 1, Revision: 1, CreatedBy: actor.UserID, UpdatedBy: actor.UserID,
				CreatedAt: now, UpdatedAt: now,
			})
		case err != nil:
			return err
		}
		if in.ExpectedRevision == 0 {
			return conflict(row.ID, 0, row.Revision)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(row.ID, in.ExpectedRevision, row.Revision)
		}
		row.Title, row.Description, row.Author, row.ChannelID = in.Title, in.Description, in.Author, &in.ChannelID
		row.ContentVersion++
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		return s.store.UpdateBlog(ctx, row, in.ExpectedRevision)
	})
	if err != nil {
		return Blog{}, err
	}
	// Recorded on the blog when it does not go live; the save stands.
	if _, err := s.publishSite(ctx, actor.OrgID, nil); err != nil {
		var failure *blogHostingFailure
		if !errors.As(err, &failure) {
			return Blog{}, err
		}
	}
	row, err := s.store.GetBlog(ctx, actor.OrgID)
	if err != nil {
		return Blog{}, err
	}
	return s.blogFromRow(ctx, row), nil
}

// PublishItemToBlog is a person's press on an approved long post.
func (s *service) PublishItemToBlog(ctx context.Context, actor Actor, in PublishItemToBlogInput) (Item, Publication, Blog, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if !actor.Person() {
		return Item{}, Publication{}, Blog{}, personOnly("publish a post to the blog")
	}
	if s.blogHost == nil {
		return Item{}, Publication{}, Blog{}, ErrBlogUnavailable
	}
	checks := []error{checkID("item_id", in.ItemID)}
	if in.ExpectedRevision != nil {
		checks = append(checks, checkRevision(*in.ExpectedRevision))
	}
	if err := firstErr(checks...); err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if blog, err := s.store.GetBlog(ctx, actor.OrgID); err == nil && blogURL(blog) == "" {
		s.refreshBlogAddress(ctx, blog)
	}
	now := s.now()
	var (
		held  *store.GtmPublication
		later bool
	)
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		blog, err := s.store.GetBlog(ctx, actor.OrgID)
		if errors.Is(err, ErrNotFound) || (err == nil && deref(blog.ChannelID) == "") {
			return ErrNoBlog
		}
		if err != nil {
			return err
		}
		base := blogURL(blog)
		if base == "" {
			return ErrBlogNoAddress
		}
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		cur := ItemStatus(row.Status)
		switch {
		case ItemFormat(row.Format) != FormatLongPost:
			return invalid("id", "only a long post is published to the blog")
		case cur != ItemApproved && cur != ItemScheduled:
			return &TransitionError{From: cur, To: ItemPublished, Reason: "only an approved post is published"}
		case in.ExpectedRevision != nil && row.Revision != *in.ExpectedRevision:
			return conflict(row.ID, *in.ExpectedRevision, row.Revision)
		case deref(row.ChannelID) != deref(blog.ChannelID):
			return invalid("id", "the post is not on the blog's channel; move it to that channel first")
		}
		if err := refuseUnfinished(row.ID, row.Title, row.EmailSubject, row.BodyMd, "publish it"); err != nil {
			return err
		}
		switch _, err := s.store.LivePublication(ctx, actor.OrgID, row.ID, deref(row.ChannelID)); {
		case err == nil:
			return ErrPublicationLive
		case !errors.Is(err, ErrNotFound):
			return err
		}
		if _, err := blogsite.RenderMarkdown(row.BodyMd); err != nil {
			return invalid("body_md", err.Error())
		}
		slug, err := s.freeSlug(ctx, actor.OrgID, blogsite.Slug(row.Title))
		if err != nil {
			return err
		}
		url := base + "/" + slug + "/"
		p := &store.GtmPublication{
			OrgID: actor.OrgID, ItemID: row.ID, ChannelID: deref(row.ChannelID), IntegrationKind: HostedBlogIntegration,
			ExternalAccountLabel: blog.Title, ItemRevision: row.Revision,
			ApprovalHash: hostedBlogHash(row.ID, row.Revision, row.Title, row.BodyMd),
			ApprovedBy:   actor.UserID, Source: string(PublicationSourceHostedBlog),
			ExternalPostID: slug, PostURL: &url, HeldAt: now, CreatedAt: now, UpdatedAt: now,
		}
		// D6: a press on a post scheduled for later approves it now and
		// publishes it then (the blog publisher workflow).
		if row.ScheduledAt != nil && row.ScheduledAt.After(now) {
			at := *row.ScheduledAt
			p.PublishAt, later = &at, true
		}
		if err := s.store.HoldPublication(ctx, p); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return ErrPublicationLive
			}
			return err
		}
		if err := s.store.SnapshotBlogPost(ctx, p, row.Title, row.BodyMd); err != nil {
			return err
		}
		held = p
		return nil
	})
	if err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if !later {
		if err := s.goLive(ctx, actor.OrgID, []*store.GtmPublication{held}); err != nil {
			return Item{}, Publication{}, Blog{}, err
		}
	}
	return s.blogAnswer(ctx, actor.OrgID, held.ItemID, held.ID)
}

// freeSlug is want, or want-2, want-3, … the first no live post of the org
// holds.
func (s *service) freeSlug(ctx context.Context, orgID, want string) (string, error) {
	for i := 1; i <= 50; i++ {
		slug := want
		if i > 1 {
			suffix := "-" + strconv.Itoa(i)
			slug = strings.TrimRight(want[:min(len(want), 80-len(suffix))], "-") + suffix
		}
		taken, err := s.store.BlogSlugTaken(ctx, orgID, slug)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
	}
	return "", invalid("title", "too many posts share this title's address; change the title")
}

// goLive publishes the site with the held publications in it, then records
// each PUBLISHED and its item PUBLISHED at its URL. When the site does not go
// live they are released (NOT_PUBLISHED, with the failure code) and the error
// is returned: nothing is recorded as published that is not.
type blogPublishLockKey struct{}

// Only hosting refusals deliberately commit their failure records. Business
// errors must escape the lock transaction and roll back all lifecycle writes.
type blogHostingFailure struct{ error }

func (e *blogHostingFailure) Unwrap() error { return e.error }

func (s *service) withBlogPublishLock(ctx context.Context, orgID string, fn func(context.Context) error) error {
	if locked, _ := ctx.Value(blogPublishLockKey{}).(string); locked == orgID {
		return fn(ctx)
	}
	var failure *blogHostingFailure
	err := s.store.WithBlogPublishLock(ctx, orgID, func(ctx context.Context) error {
		err := fn(context.WithValue(ctx, blogPublishLockKey{}, orgID))
		if errors.As(err, &failure) {
			return nil // Deliberately persist hosting failure bookkeeping only.
		}
		return err
	})
	if err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	return nil
}

func (s *service) goLive(ctx context.Context, orgID string, holds []*store.GtmPublication) error {
	return s.withBlogPublishLock(ctx, orgID, func(ctx context.Context) error {
		return s.goLiveLocked(ctx, orgID, holds)
	})
}

func (s *service) goLiveLocked(ctx context.Context, orgID string, holds []*store.GtmPublication) error {
	ids := make([]string, 0, len(holds))
	for _, h := range holds {
		ids = append(ids, h.ID)
	}
	rendered, err := s.publishSite(ctx, orgID, ids)
	if err != nil {
		var failure *blogHostingFailure
		if !errors.As(err, &failure) {
			return err
		}
		code := publishErrCode(err)
		for _, h := range holds {
			// Scheduled approvals survive outages; permanent refusals require a new press.
			if h.PublishAt != nil && !blogRefused(err) && !errors.Is(err, blogsite.ErrNotRenderable) {
				continue
			}
			if rerr := s.store.ReleasePublication(ctx, orgID, h.ID, h.ApprovalHash, PublicationRelease{FailureCode: code, At: s.now()}); rerr != nil {
				s.log.WarnContext(ctx, "gtm: a blog post that did not go live stays held", "publication_id", h.ID, "error", rerr)
			}
		}
		return err
	}
	now := s.now()
	return s.store.InTx(ctx, func(ctx context.Context) error {
		for _, h := range holds {
			if err := s.store.RecordPublished(ctx, orgID, h.ID, h.ApprovalHash, PublicationRecord{ExternalPostID: h.ExternalPostID, PostURL: deref(h.PostURL), At: now}); err != nil {
				return err
			}
			row, err := s.store.GetItem(ctx, orgID, h.ItemID)
			if err != nil {
				return err
			}
			expected := row.Revision
			url := deref(h.PostURL)
			row.Status, row.PublishedURL = string(ItemPublished), &url
			if _, err := s.writeItem(ctx, orgID, row, expected); err != nil {
				return err
			}
		}
		// The content moved (the posts are PUBLISHED now), and the live
		// site already shows them: it was rendered with them. Unless
		// something else changed since the render, the site is current.
		version, err := s.store.BumpBlogContent(ctx, orgID, now)
		if err != nil || version != rendered+1 {
			return err
		}
		blog, err := s.store.GetBlog(ctx, orgID)
		if err != nil {
			return err
		}
		return s.store.RecordBlogPublish(ctx, orgID, version, BlogSite{
			Project: blog.SiteProject, Environment: blog.SiteEnvironment, EnvironmentID: blog.SiteEnvironmentID,
			ReleaseDigest: blog.ReleaseDigest, Hostname: blog.Hostname, CustomDomain: blog.CustomDomain,
		}, now)
	})
}

// blogRefused reports a publish the platform refused, which trying again does
// not change, as opposed to one that failed.
func blogRefused(err error) bool {
	return errors.Is(err, ErrBlogHeld) || errors.Is(err, ErrBlogNeedsEmail) || errors.Is(err, ErrBlogUnavailable)
}

func publishErrCode(err error) string {
	switch {
	case errors.Is(err, ErrBlogHeld):
		return blogErrHeld
	case errors.Is(err, ErrBlogNeedsEmail):
		return blogErrNeedsEmail
	case errors.Is(err, ErrBlogUnavailable):
		return blogErrUnavailable
	case errors.Is(err, blogsite.ErrNotRenderable):
		return blogErrRender
	}
	return blogErrFailed
}

// publishSite renders the blog at its current content (the PUBLISHED posts,
// and the held ones named in also) and publishes it, until the live site is
// at the content it rendered: a publish that lost a race with a newer change
// renders again (with also, once: the caller records what it rendered). It
// answers the content version it last rendered. Its error is recorded on the
// blog as a fixed code.
func (s *service) publishSite(ctx context.Context, orgID string, also []string) (int64, error) {
	var version int64
	err := s.withBlogPublishLock(ctx, orgID, func(ctx context.Context) error {
		var err error
		version, err = s.publishSiteLocked(ctx, orgID, also)
		return err
	})
	return version, err
}

func (s *service) publishSiteLocked(ctx context.Context, orgID string, also []string) (int64, error) {
	if s.blogHost == nil {
		return 0, ErrBlogUnavailable
	}
	var version int64
	for range blogPublishAttempts {
		blog, err := s.store.GetBlog(ctx, orgID)
		if err != nil {
			return 0, err
		}
		version = blog.ContentVersion
		posts, err := s.store.ListBlogPosts(ctx, orgID, also)
		if err != nil {
			return 0, err
		}
		in := make([]blogsite.Post, 0, len(posts))
		for _, p := range posts {
			in = append(in, blogsite.Post{Slug: p.Slug, Title: p.Title, BodyMD: p.BodyMD, PublishedAt: p.PublishedAt})
		}
		files, err := blogsite.Render(blogsite.Blog{Title: blog.Title, Description: blog.Description, Author: blog.Author, BaseURL: blogURL(blog)}, in)
		var tgz []byte
		if err == nil {
			tgz, err = blogsite.Pack(files)
		}
		if err != nil {
			s.recordPublishError(ctx, orgID, err)
			return 0, &blogHostingFailure{fmt.Errorf("%w: %w", ErrBlogPublishFailed, err)}
		}
		site, _, err := s.blogHost.Publish(ctx, orgID, tgz)
		if err != nil {
			s.recordPublishError(ctx, orgID, err)
			if blogRefused(err) {
				return 0, &blogHostingFailure{err}
			}
			s.log.WarnContext(ctx, "gtm: blog publish failed", "org_id", orgID, "error", err)
			return 0, &blogHostingFailure{ErrBlogPublishFailed}
		}
		if err := s.store.RecordBlogPublish(ctx, orgID, version, site, s.now()); err != nil {
			return 0, err
		}
		after, err := s.store.GetBlog(ctx, orgID)
		if err != nil {
			return 0, err
		}
		if after.ContentVersion <= version || len(also) > 0 {
			return version, nil
		}
	}
	// Still behind after every attempt: the blog stays stale, and the next
	// publish (the blog publisher's run) catches up.
	return version, nil
}

func (s *service) recordPublishError(ctx context.Context, orgID string, err error) {
	if rerr := s.store.RecordBlogPublishError(ctx, orgID, publishErrCode(err), s.now()); rerr != nil {
		s.log.WarnContext(ctx, "gtm: blog publish error not recorded", "org_id", orgID, "error", rerr)
	}
}

// blogAnswer reads back what a press or unpublish answers.
func (s *service) blogAnswer(ctx context.Context, orgID, itemID, pubID string) (Item, Publication, Blog, error) {
	row, err := s.store.GetItem(ctx, orgID, itemID)
	if err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	item := itemFromRow(row)
	pubs, err := s.store.ListPublications(ctx, orgID, itemID, 0)
	if err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	var pub Publication
	for _, p := range pubs {
		if p.ID == pubID {
			pub = publicationFromRow(p)
		}
	}
	if len(pubs) > 0 {
		latest := publicationFromRow(pubs[0])
		item.LatestPublication = &latest
	}
	blog, err := s.store.GetBlog(ctx, orgID)
	if err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	return item, pub, s.blogFromRow(ctx, blog), nil
}

// UnpublishItemFromBlog takes a post off the blog: a person's act. The
// withdrawal is recorded whatever happens next; the site is then published
// without the post, and a publish that does not go live leaves the blog stale
// (and says why) for the next one to repair.
func (s *service) UnpublishItemFromBlog(ctx context.Context, actor Actor, itemID string) (Item, Publication, Blog, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if !actor.Person() {
		return Item{}, Publication{}, Blog{}, personOnly("take a post off the blog")
	}
	if err := checkID("item_id", itemID); err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if locked, _ := ctx.Value(blogPublishLockKey{}).(string); locked != actor.OrgID {
		var item Item
		var pub Publication
		var blog Blog
		err := s.withBlogPublishLock(ctx, actor.OrgID, func(ctx context.Context) error {
			var err error
			item, pub, blog, err = s.UnpublishItemFromBlog(ctx, actor, itemID)
			return err
		})
		return item, pub, blog, err
	}
	now := s.now()
	var pubID string
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, itemID)
		if err != nil {
			return s.notFound(ctx, err, "item", itemID)
		}
		live, err := s.store.LivePublication(ctx, actor.OrgID, row.ID, deref(row.ChannelID))
		if errors.Is(err, ErrNotFound) || (err == nil && live.IntegrationKind != HostedBlogIntegration) {
			return ErrNotOnBlog
		}
		if err != nil {
			return err
		}
		pubID = live.ID
		if err := s.store.WithdrawPublication(ctx, actor.OrgID, live.ID, now); err != nil {
			return err
		}
		if PublicationStatus(live.Status) == PublicationPublished {
			// A post paused or edited while it was live keeps its status.
			// It is written all the same: the web app compares that time with
			// the blog's last publish to say whether the post is still online.
			expected := row.Revision
			if ItemStatus(row.Status) == ItemPublished {
				row.Status = string(ItemApproved)
			}
			row.PublishedURL = nil
			if _, err := s.writeItem(ctx, actor.OrgID, row, expected); err != nil {
				return err
			}
			if _, err := s.store.BumpBlogContent(ctx, actor.OrgID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Item{}, Publication{}, Blog{}, err
	}
	if _, err := s.publishSite(ctx, actor.OrgID, nil); err != nil {
		var failure *blogHostingFailure
		if !errors.As(err, &failure) {
			return Item{}, Publication{}, Blog{}, err
		}
	}
	return s.blogAnswer(ctx, actor.OrgID, itemID, pubID)
}

// RunBlogPublisher is the blog publisher workflow's step: it publishes the
// held posts whose time has come (each under the person's approval of its
// text, released when the text changed since), republishes a stale blog,
// and lists the approved posts waiting for a press. An agent may run it: it
// publishes only what a person approved.
func (s *service) RunBlogPublisher(ctx context.Context, actor Actor) (BlogPublisherRun, error) {
	if err := s.admit(ctx, actor); err != nil {
		return BlogPublisherRun{}, err
	}
	if locked, _ := ctx.Value(blogPublishLockKey{}).(string); locked != actor.OrgID {
		var out BlogPublisherRun
		err := s.withBlogPublishLock(ctx, actor.OrgID, func(ctx context.Context) error {
			var err error
			out, err = s.RunBlogPublisher(ctx, actor)
			return err
		})
		return out, err
	}
	var out BlogPublisherRun
	blog, err := s.store.GetBlog(ctx, actor.OrgID)
	if errors.Is(err, ErrNotFound) {
		return out, ErrNoBlog
	}
	if err != nil {
		return out, err
	}
	now := s.now()
	due, err := s.store.ListDueBlogHolds(ctx, actor.OrgID, now)
	if err != nil {
		return out, err
	}
	var live []*store.GtmPublication
	for _, h := range due {
		row, err := s.store.GetItem(ctx, actor.OrgID, h.ItemID)
		if err != nil {
			return out, err
		}
		post := BlogReadyPost{ItemID: row.ID, Title: row.Title, Revision: row.Revision, ScheduledAt: row.ScheduledAt}
		st := ItemStatus(row.Status)
		code := ""
		switch {
		case row.Revision != h.ItemRevision || hostedBlogHash(row.ID, row.Revision, row.Title, row.BodyMd) != h.ApprovalHash ||
			(st != ItemApproved && st != ItemScheduled):
			code = blogErrChanged
		case len(UnfinishedMarkers(row.Title, row.EmailSubject, row.BodyMd)) > 0:
			// Pressed before the guard: the approved hash does not say
			// the text was ever checked, so it never goes out as it is.
			code = blogErrUnfinished
		}
		if code != "" {
			if err := s.store.ReleasePublication(ctx, actor.OrgID, h.ID, h.ApprovalHash, PublicationRelease{FailureCode: code, At: now}); err != nil {
				return out, err
			}
			out.Released = append(out.Released, post)
			continue
		}
		live = append(live, h)
		out.Published = append(out.Published, post)
	}
	if s.blogHost == nil {
		return out, ErrBlogUnavailable
	}
	switch {
	case len(live) > 0:
		if err := s.goLive(ctx, actor.OrgID, live); err != nil {
			var failure *blogHostingFailure
			if !errors.As(err, &failure) {
				return out, err
			}
			out.Published, out.PublishError = nil, publishErrCode(err)
		} else {
			out.Republished = true
		}
	case blog.PublishedVersion < blog.ContentVersion:
		if _, err := s.publishSite(ctx, actor.OrgID, nil); err != nil {
			var failure *blogHostingFailure
			if !errors.As(err, &failure) {
				return out, err
			}
			out.PublishError = publishErrCode(err)
		} else {
			out.Republished = true
		}
	}
	if ch := deref(blog.ChannelID); ch != "" {
		if out.Ready, err = s.store.ListBlogReady(ctx, actor.OrgID, ch, 25); err != nil {
			return out, err
		}
	}
	if fresh, err := s.store.GetBlog(ctx, actor.OrgID); err == nil {
		out.URL = blogURL(fresh)
	}
	return out, nil
}
