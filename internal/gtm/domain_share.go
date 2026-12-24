// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"
)

// ShareTargetKind is what a share link shares (gtm_share_links.target_kind).
type ShareTargetKind string

// ShareTargetKind values.
const (
	ShareTargetItem  ShareTargetKind = "GTM_SHARE_TARGET_KIND_ITEM"
	ShareTargetAsset ShareTargetKind = "GTM_SHARE_TARGET_KIND_ASSET"
)

// ShareLinkStatus is where a share link is (gtm_share_links.status). Only an
// ACTIVE link that has not expired serves.
type ShareLinkStatus string

// ShareLinkStatus values.
const (
	ShareLinkDraft   ShareLinkStatus = "GTM_SHARE_LINK_STATUS_DRAFT"
	ShareLinkActive  ShareLinkStatus = "GTM_SHARE_LINK_STATUS_ACTIVE"
	ShareLinkRevoked ShareLinkStatus = "GTM_SHARE_LINK_STATUS_REVOKED"
)

// ShareViewKind is what an open of a link fetched (gtm_share_views.kind).
type ShareViewKind string

// ShareViewKind values.
const (
	ShareViewPage     ShareViewKind = "GTM_SHARE_VIEW_KIND_VIEW"
	ShareViewDownload ShareViewKind = "GTM_SHARE_VIEW_KIND_DOWNLOAD"
)

// ShareClient is a coarse class of what opened a link, read from its user
// agent (gtm_share_views.client). Only a browser's open counts as the link
// being opened.
type ShareClient string

// ShareClient values.
const (
	ShareClientBrowser     ShareClient = "GTM_SHARE_CLIENT_BROWSER"
	ShareClientMailScanner ShareClient = "GTM_SHARE_CLIENT_MAIL_SCANNER"
	ShareClientLinkPreview ShareClient = "GTM_SHARE_CLIENT_LINK_PREVIEW"
	ShareClientOther       ShareClient = "GTM_SHARE_CLIENT_OTHER"
)

// Share link limits.
const (
	// MaxShareLinkLabelLen is the longest label a link may carry.
	MaxShareLinkLabelLen = 200
	// MaxShareLinkLifetime is the furthest away a link's expiry may be.
	MaxShareLinkLifetime = 366 * 24 * time.Hour
	// MaxShareViewsStored is how many view rows one link stores; its
	// counters keep counting past it.
	MaxShareViewsStored = 1000
)

// ShareLink is one share link (gtm_share_links), as clients see it: the
// token hash is left out, and URL is set only on the result of the call
// that made the link.
type ShareLink struct {
	ID                 string
	OrgID              string
	TargetKind         ShareTargetKind
	ItemID             string
	AssetID            string
	Status             ShareLinkStatus
	RecipientContactID string
	RecipientLabel     string
	Label              string
	SnapshotTitle      string
	SnapshotRevision   int32
	ExpiresAt          *time.Time
	AllowDownload      bool
	NotifyOnView       bool
	CreatedBy          string
	CreatedByKind      WrittenBy
	ActivatedBy        string
	ActivatedAt        *time.Time
	RevokedBy          string
	RevokedAt          *time.Time
	ViewCount          int32
	FirstViewedAt      *time.Time
	LastViewedAt       *time.Time
	Revision           int32
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// URL is <share origin>/s/<token>: only on CreateShareLink's result.
	URL string
	// Live is whether it serves now: ACTIVE and not expired.
	Live bool
}

// ShareView is one recorded open of a link (gtm_share_views).
type ShareView struct {
	ID       string
	LinkID   string
	ViewedAt time.Time
	Kind     ShareViewKind
	Client   ShareClient
}

// CreateShareLinkInput is the input to Service.CreateShareLink: exactly one
// of ItemID and AssetID.
type CreateShareLinkInput struct {
	ItemID  string
	AssetID string
	// RecipientContactID makes a per-recipient link for a contact of the
	// org; "" for none.
	RecipientContactID string
	Label              string
	// ExpiresAt is when it stops serving; nil is never.
	ExpiresAt *time.Time
	// AllowDownload (an asset link) and NotifyOnView are true when nil.
	AllowDownload *bool
	NotifyOnView  *bool
	// Activate activates it at once: a person's act.
	Activate bool
}

// ShareLinkRef names a link at the revision the caller read.
type ShareLinkRef struct {
	ID               string
	ExpectedRevision int32
}

// UpdateShareLinkInput is the input to Service.UpdateShareLink.
type UpdateShareLinkInput struct {
	ID               string
	ExpectedRevision int32
	Label            *string
	// ExpiresAt, set, is the new expiry; ClearExpiresAt removes it. Not
	// both.
	ExpiresAt      *time.Time
	ClearExpiresAt bool
	// Resnapshot takes an active item link's item as it is now.
	Resnapshot bool
}

// ListShareLinksInput lists the links to exactly one of an item and an
// asset.
type ListShareLinksInput struct {
	ItemID    string
	AssetID   string
	PageSize  int
	PageToken string
}

// ListShareLinksResult is a page of links, newest first.
type ListShareLinksResult struct {
	Links         []ShareLink
	NextPageToken string
}

// ListShareViewsInput lists one link's views.
type ListShareViewsInput struct {
	LinkID    string
	PageSize  int
	PageToken string
}

// ListShareViewsResult is a page of views, newest first.
type ListShareViewsResult struct {
	Views         []ShareView
	NextPageToken string
}

// ShareLinkFilter is what Store.ListShareLinks matches: an org's links to
// one item or one asset.
type ShareLinkFilter struct {
	OrgID   string
	ItemID  string
	AssetID string
	Limit   int
	Offset  int
}

// OpenShareInput is one open of the public share page (Service.OpenShare).
type OpenShareInput struct {
	// Token is the link's token, from its URL.
	Token string
	// Kind is the page or, for an asset link, its file.
	Kind ShareViewKind
	// Client is the opener's class, from its user agent.
	Client ShareClient
	// Record is false for a request that fetches nothing (HEAD): nothing
	// is recorded and no download URL is minted.
	Record bool
}

// SharedContent is what an open link serves: nothing of the org beyond the
// shared object.
type SharedContent struct {
	Kind ShareTargetKind
	// Title is the item's title as activated, or the asset's filename.
	Title string
	// BodyMD is an item link's markdown as activated.
	BodyMD string
	// PerRecipient is whether the link was made for one person.
	PerRecipient bool
	// DeploymentOrg is whether the link's org is one the deployment itself
	// names (GtmConfig.allowed_org_ids), not one granted GTM or that turned
	// it on: only such an org's page may carry the Reliant letterhead.
	DeploymentOrg bool
	ExpiresAt     *time.Time
	// An asset link's file: its name, type and size, whether it is shown
	// inline (images and video), and whether it may be downloaded.
	Filename      string
	ContentType   string
	SizeBytes     int64
	Inline        bool
	AllowDownload bool
	// DownloadURL is a short-lived presigned GET of the file: set on a
	// recorded DOWNLOAD open only.
	DownloadURL string
}

// ShareNotices tells a link's creator that it was opened: the first-view
// Inbox notice (design-repo-free-gtm.md §2.3). Called once per link, on
// its first counted open, with the link as it is after that open.
type ShareNotices interface {
	FirstView(ctx context.Context, link ShareLink) error
}
