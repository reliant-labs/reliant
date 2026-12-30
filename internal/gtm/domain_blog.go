// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// HostedBlogIntegration is the integration kind of a channel whose posts are
// published to the org's hosted blog (gtm_blogs): no connection, the blog is
// the platform's.
const HostedBlogIntegration = "hosted_blog"

// PublicationSourceHostedBlog is a person's press publishing a post to the
// org's hosted blog (PublishItemToBlog).
const PublicationSourceHostedBlog PublicationSource = "GTM_PUBLICATION_SOURCE_HOSTED_BLOG"

// PublicationWithdrawn is a hosted blog post a person took down.
const PublicationWithdrawn PublicationStatus = "GTM_PUBLICATION_STATUS_WITHDRAWN"

// Blog is an org's hosted blog, as clients see it.
type Blog struct {
	ID          string
	Title       string
	Description string
	Author      string
	ChannelID   string
	// URL is the blog's canonical https origin: its live custom domain,
	// else its platform hostname; "" before the platform has minted one.
	URL          string
	Hostname     string
	CustomDomain string
	// SiteProject is the app the platform hosts it as (where a custom domain
	// is bound).
	SiteProject      string
	LastPublishError string
	LastPublishedAt  *time.Time
	PostCount        int32
	// Stale is true while the live site is behind what the blog shows.
	Stale    bool
	Revision int32
}

// BlogStatus is GetBlog's answer.
type BlogStatus struct {
	// Blog is nil when the org has not set one up.
	Blog *Blog
	// Available reports whether this deployment can host a blog.
	Available bool
}

// SaveBlogInput is the input to Service.SaveBlog.
type SaveBlogInput struct {
	// ExpectedRevision is 0 to set the blog up.
	ExpectedRevision int32
	Title            string
	Description      string
	Author           string
	ChannelID        string
}

// PublishItemToBlogInput is the input to Service.PublishItemToBlog.
type PublishItemToBlogInput struct {
	ItemID           string
	ExpectedRevision *int32
}

// BlogPost is a post the blog shows: a PUBLISHED HOSTED_BLOG publication and
// its item's text.
type BlogPost struct {
	PublicationID string
	ItemID        string
	Slug          string
	Title         string
	BodyMD        string
	PublishedAt   time.Time
}

// BlogReadyPost is an approved long post on the blog's channel that is not
// on the blog: waiting for a person's press.
type BlogReadyPost struct {
	ItemID      string
	Title       string
	Revision    int32
	ScheduledAt *time.Time
}

// BlogPublisherRun is what one run of the blog publisher did
// (RunBlogPublisher).
type BlogPublisherRun struct {
	// Published are the held posts whose time came and that went live.
	Published []BlogReadyPost
	// Released are the held posts that did not go live, with why
	// (failure codes): their text changed since the press, say.
	Released []BlogReadyPost
	// Republished is true when the site was published again.
	Republished bool
	// PublishError is why a publish did not go live ("" when it did, or
	// none was needed): a fixed code.
	PublishError string
	// Ready are the approved posts waiting for a press, at most 25.
	Ready []BlogReadyPost
	// URL is the blog's address ("" before it has one).
	URL string
}

// BlogSite is where the platform hosts an org's blog.
type BlogSite struct {
	Project       string
	Environment   string
	EnvironmentID string
	ReleaseDigest string
	// Hostname is the platform hostname, "" until minted.
	Hostname string
	// CustomDomain is the first live custom domain bound to the site, "" for
	// none.
	CustomDomain string
}

// BlogHost publishes and reads an org's hosted blog site: control-plane's
// StaticSiteInternalService on a hosted deployment, nil on one that cannot
// host a blog.
type BlogHost interface {
	// Publish replaces the org's blog site with exactly siteTarGz.
	// ErrBlogHeld when the org's hosting holds it (no plan, a limit);
	// ErrBlogNeedsEmail when the org's owner has no email;
	// ErrBlogUnavailable when the platform cannot host it.
	Publish(ctx context.Context, orgID string, siteTarGz []byte) (site BlogSite, unchanged bool, err error)
	// Site reads where it lives; ErrNotFound when it was never published.
	Site(ctx context.Context, orgID string) (BlogSite, error)
}

// Blog errors.
var (
	// ErrBlogUnavailable is a blog call in a process with no BlogHost, or a
	// platform that cannot host the blog (FailedPrecondition).
	ErrBlogUnavailable = svcerr.FailedPrecondition("this deployment cannot host a blog")
	// ErrNoBlog is a publish before a person set the blog up
	// (FailedPrecondition).
	ErrNoBlog = svcerr.FailedPrecondition("set the blog up first, in GTM settings")
	// ErrBlogHeld is a publish the org's hosting did not admit
	// (FailedPrecondition): the org needs a plan, or room under a limit.
	ErrBlogHeld = svcerr.FailedPrecondition("the org's hosting did not admit the blog: it needs a plan, or room under its hosting limits; nothing was published")
	// ErrBlogNeedsEmail is a publish refused because the org's owner has no
	// email on their account (FailedPrecondition). Nothing on the site changes
	// until there is one, so a post taken off the blog stays online.
	ErrBlogNeedsEmail = svcerr.FailedPrecondition("the organization's owner has no email address on their account, and publishing needs one; nothing on the blog was changed")
	// ErrBlogPublishFailed is a publish the platform did not complete
	// (Unavailable): nothing new went live; pressing again retries.
	ErrBlogPublishFailed = svcerr.Unavailable("the blog could not be published just now; nothing new went live, try again")
	// ErrBlogNoAddress is a press before the blog's address is known
	// (FailedPrecondition): the platform mints it shortly after the blog is
	// set up.
	ErrBlogNoAddress = svcerr.FailedPrecondition("the blog's address is not ready yet; try again in a minute")
	// ErrNotOnBlog is an unpublish of a post that is not on the blog
	// (FailedPrecondition).
	ErrNotOnBlog = svcerr.FailedPrecondition("this post is not on the blog")
)
