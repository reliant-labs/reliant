// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
)

// Share links (design-repo-free-gtm.md §2.3): a link that publishes one
// item or one asset to whoever holds its URL, <share origin>/s/<token>.
//
// The token is 16 random bytes, base64url (22 characters), and only its
// SHA-256 is stored, so the database cannot open a link and the token is
// returned once, by the call that makes it. An agent makes links in DRAFT;
// only a person activates one, which for an item takes the snapshot the
// link serves from then on, or revokes one. The public page
// (internal/gtm/sharepage) reads through OpenShare, which takes no actor:
// every failure there, an unknown token, a DRAFT, revoked or expired link,
// an org no longer entitled to GTM or an activator who left it, is the bare
// ErrNotFound, so a token cannot be probed.

// shareTokenBytes is the token's entropy: 128 bits.
const shareTokenBytes = 16

// shareTokenLen is the token's length in base64url without padding.
var shareTokenLen = base64.RawURLEncoding.EncodedLen(shareTokenBytes)

// ShareOrigin parses a configured share origin (GtmConfig.share_origin)
// into its canonical form, scheme://host[:port] with no path: https, or
// http for a loopback host (a dev stack). "" is off; anything else that
// does not parse is an error.
func ShareOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", fmt.Errorf("gtm: share origin %q is not scheme://host", raw)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	default:
		return "", fmt.Errorf("gtm: share origin %q must be https (http only for localhost)", raw)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

// newShareToken returns a fresh token and its hash.
func newShareToken() (token, hash string, err error) {
	b := make([]byte, shareTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("gtm: share token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, ShareTokenHash(token), nil
}

// ShareTokenHash is the stored form of a token: lowercase hex SHA-256.
func ShareTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ValidShareToken reports whether s has a token's shape: 22 base64url
// characters that decode to 16 bytes. Anything else is refused before any
// read.
func ValidShareToken(s string) bool {
	if len(s) != shareTokenLen {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == shareTokenBytes
}

// ShareURL is a token's link under origin.
func ShareURL(origin, token string) string { return origin + "/s/" + token }

func (s *service) shareLinkOut(row *store.GtmShareLink, url string) ShareLink {
	l := ShareLink{
		ID:                 row.ID,
		OrgID:              row.OrgID,
		TargetKind:         ShareTargetKind(row.TargetKind),
		ItemID:             deref(row.ItemID),
		AssetID:            deref(row.AssetID),
		Status:             ShareLinkStatus(row.Status),
		RecipientContactID: deref(row.RecipientContactID),
		RecipientLabel:     row.RecipientLabel,
		Label:              row.Label,
		SnapshotTitle:      row.SnapshotTitle,
		ExpiresAt:          utcPtr(row.ExpiresAt),
		AllowDownload:      row.AllowDownload == nil || *row.AllowDownload,
		NotifyOnView:       row.NotifyOnView == nil || *row.NotifyOnView,
		CreatedBy:          row.CreatedBy,
		CreatedByKind:      WrittenBy(row.CreatedByKind),
		ActivatedBy:        row.ActivatedBy,
		ActivatedAt:        utcPtr(row.ActivatedAt),
		RevokedBy:          row.RevokedBy,
		RevokedAt:          utcPtr(row.RevokedAt),
		ViewCount:          row.ViewCount,
		FirstViewedAt:      utcPtr(row.FirstViewedAt),
		LastViewedAt:       utcPtr(row.LastViewedAt),
		Revision:           row.Revision,
		CreatedAt:          row.CreatedAt.UTC(),
		UpdatedAt:          row.UpdatedAt.UTC(),
		URL:                url,
	}
	if row.SnapshotRevision != nil {
		l.SnapshotRevision = *row.SnapshotRevision
	}
	l.Live = shareLive(row, s.now())
	return l
}

// shareLive is whether row serves at now.
func shareLive(row *store.GtmShareLink, now time.Time) bool {
	return ShareLinkStatus(row.Status) == ShareLinkActive && (row.ExpiresAt == nil || now.Before(*row.ExpiresAt))
}

func (s *service) checkShareExpiry(at *time.Time) error {
	if at == nil {
		return nil
	}
	now := s.now()
	switch {
	case !at.After(now):
		return invalid("expires_at", "in the future")
	case at.Sub(now) > MaxShareLinkLifetime:
		return invalid("expires_at", "at most a year away")
	}
	return nil
}

// snapshotItem takes item as an item link serves it.
func snapshotItem(row *store.GtmShareLink, item *store.GtmItem) error {
	if strings.TrimSpace(item.BodyMd) == "" {
		return invalid("item_id", "the item has no text to share yet")
	}
	sum := sha256.Sum256([]byte(item.BodyMd))
	row.SnapshotTitle = item.Title
	row.SnapshotMd = ptr(item.BodyMd)
	row.SnapshotSha256 = ptr(hex.EncodeToString(sum[:]))
	row.SnapshotRevision = ptr(item.Revision)
	return nil
}

// shareableAsset reads an asset a link may share: the org's, READY, with
// storage configured; allowDownload false needs a type shown inline.
func (s *service) shareableAsset(ctx context.Context, orgID, id string, allowDownload bool) (*store.GtmAsset, error) {
	if s.assets == nil {
		return nil, ErrAssetsUnavailable
	}
	asset, err := s.store.GetAsset(ctx, orgID, id)
	if err != nil {
		return nil, s.notFound(ctx, err, "asset", id)
	}
	if AssetStatus(asset.Status) != AssetReady {
		return nil, ErrAssetNotReady
	}
	if !allowDownload && !inlineAssetTypes[mediaType(asset.ContentType)] {
		return nil, invalid("allow_download", "only images and video can be shared without a download")
	}
	return asset, nil
}

// recipientLabel is how a link names its contact: "Name (Account)", the
// name alone, or the address.
func (s *service) recipientLabel(ctx context.Context, orgID, contactID string) (string, error) {
	c, err := s.store.GetContact(ctx, orgID, contactID)
	if errors.Is(err, ErrNotFound) {
		return "", &LinkError{Field: "recipient_contact_id", ID: contactID}
	}
	if err != nil {
		return "", err
	}
	label := strings.TrimSpace(c.Name)
	if label == "" {
		label = c.Email
	}
	if c.AccountID != nil {
		if a, err := s.store.GetAccount(ctx, orgID, *c.AccountID); err == nil && strings.TrimSpace(a.Name) != "" {
			label += " (" + strings.TrimSpace(a.Name) + ")"
		}
	}
	if r := []rune(label); len(r) > 300 {
		label = string(r[:300])
	}
	return label, nil
}

// activate makes row ACTIVE for actor at now, snapshotting its item.
func (s *service) activateShare(ctx context.Context, actor Actor, row *store.GtmShareLink, now time.Time) error {
	if row.ExpiresAt != nil && !now.Before(*row.ExpiresAt) {
		return ErrShareLinkExpired
	}
	switch ShareTargetKind(row.TargetKind) {
	case ShareTargetItem:
		item, err := s.store.GetItem(ctx, actor.OrgID, deref(row.ItemID))
		if err != nil {
			return s.notFound(ctx, err, "item", deref(row.ItemID))
		}
		// A live link shows the item to whoever has it: never with a
		// template's review notes or placeholders still in it.
		if err := refuseUnfinished(item.ID, item.Title, item.EmailSubject, item.BodyMd, "activate the link"); err != nil {
			return err
		}
		if err := snapshotItem(row, item); err != nil {
			return err
		}
	case ShareTargetAsset:
		if _, err := s.shareableAsset(ctx, actor.OrgID, deref(row.AssetID), row.AllowDownload == nil || *row.AllowDownload); err != nil {
			return err
		}
	}
	row.Status = string(ShareLinkActive)
	row.ActivatedBy = actor.UserID
	row.ActivatedAt = &now
	return nil
}

// CreateShareLink makes a link to an item or a READY asset; a person may
// activate it in the same call.
func (s *service) CreateShareLink(ctx context.Context, actor Actor, in CreateShareLinkInput) (ShareLink, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ShareLink{}, err
	}
	if in.Activate && !actor.Person() {
		return ShareLink{}, personOnly("activate a share link")
	}
	if s.shareOrigin == "" {
		return ShareLink{}, ErrShareLinksUnavailable
	}
	if (in.ItemID == "") == (in.AssetID == "") {
		return ShareLink{}, invalid("target", "exactly one of item_id and asset_id")
	}
	if err := firstErr(checkLen("label", in.Label, 0, MaxShareLinkLabelLen), s.checkShareExpiry(in.ExpiresAt)); err != nil {
		return ShareLink{}, err
	}
	allowDownload := in.AllowDownload == nil || *in.AllowDownload
	if in.ItemID != "" && !allowDownload {
		return ShareLink{}, invalid("allow_download", "an asset link's only")
	}
	now := s.now()
	row := &store.GtmShareLink{
		ID:            ulid.Make().String(),
		OrgID:         actor.OrgID,
		Status:        string(ShareLinkDraft),
		Label:         strings.TrimSpace(in.Label),
		ExpiresAt:     utcPtr(in.ExpiresAt),
		AllowDownload: ptr(allowDownload),
		NotifyOnView:  ptr(in.NotifyOnView == nil || *in.NotifyOnView),
		CreatedBy:     actor.UserID,
		CreatedByKind: string(actor.writtenBy()),
		Revision:      1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if !actor.Person() {
		row.CreatedChatID = actor.ChatID
	}
	if in.ItemID != "" {
		row.TargetKind = string(ShareTargetItem)
		row.ItemID = ptr(in.ItemID)
		if _, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID); err != nil {
			return ShareLink{}, s.notFound(ctx, err, "item", in.ItemID)
		}
	} else {
		row.TargetKind = string(ShareTargetAsset)
		row.AssetID = ptr(in.AssetID)
		if _, err := s.shareableAsset(ctx, actor.OrgID, in.AssetID, allowDownload); err != nil {
			return ShareLink{}, err
		}
	}
	if in.RecipientContactID != "" {
		label, err := s.recipientLabel(ctx, actor.OrgID, in.RecipientContactID)
		if err != nil {
			return ShareLink{}, err
		}
		row.RecipientContactID = ptr(in.RecipientContactID)
		row.RecipientLabel = label
	}
	if in.Activate {
		if err := s.activateShare(ctx, actor, row, now); err != nil {
			return ShareLink{}, err
		}
	}
	token, hash, err := newShareToken()
	if err != nil {
		return ShareLink{}, err
	}
	row.TokenHash = hash
	if err := s.store.CreateShareLink(ctx, row); err != nil {
		return ShareLink{}, err
	}
	return s.shareLinkOut(row, ShareURL(s.shareOrigin, token)), nil
}

// changeShareLink is the read-check-write every link change shares: a
// person's, at the revision read, on a link that is not revoked.
func (s *service) changeShareLink(ctx context.Context, actor Actor, ref ShareLinkRef, action string, change func(ctx context.Context, row *store.GtmShareLink, now time.Time) error) (ShareLink, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ShareLink{}, err
	}
	if !actor.Person() {
		return ShareLink{}, personOnly(action)
	}
	if err := firstErr(checkID("id", ref.ID), checkRevision(ref.ExpectedRevision)); err != nil {
		return ShareLink{}, err
	}
	var out *store.GtmShareLink
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetShareLink(ctx, actor.OrgID, ref.ID)
		if err != nil {
			return s.notFound(ctx, err, "share link", ref.ID)
		}
		if row.Revision != ref.ExpectedRevision {
			return conflict(ref.ID, ref.ExpectedRevision, row.Revision)
		}
		if ShareLinkStatus(row.Status) == ShareLinkRevoked {
			return ErrShareLinkRevoked
		}
		now := s.now()
		if err := change(ctx, row, now); err != nil {
			return err
		}
		row.UpdatedAt = now
		if err := s.store.UpdateShareLink(ctx, row, ref.ExpectedRevision); err != nil {
			return err
		}
		row.Revision = ref.ExpectedRevision + 1
		out = row
		return nil
	})
	if err != nil {
		return ShareLink{}, err
	}
	return s.shareLinkOut(out, ""), nil
}

// ActivateShareLink makes a DRAFT link serve.
func (s *service) ActivateShareLink(ctx context.Context, actor Actor, in ShareLinkRef) (ShareLink, error) {
	return s.changeShareLink(ctx, actor, in, "activate a share link", func(ctx context.Context, row *store.GtmShareLink, now time.Time) error {
		if s.shareOrigin == "" {
			return ErrShareLinksUnavailable
		}
		if ShareLinkStatus(row.Status) != ShareLinkDraft {
			return ErrShareLinkNotDraft
		}
		return s.activateShare(ctx, actor, row, now)
	})
}

// RevokeShareLink stops a link for good.
func (s *service) RevokeShareLink(ctx context.Context, actor Actor, in ShareLinkRef) (ShareLink, error) {
	return s.changeShareLink(ctx, actor, in, "revoke a share link", func(_ context.Context, row *store.GtmShareLink, now time.Time) error {
		row.Status = string(ShareLinkRevoked)
		row.RevokedBy = actor.UserID
		row.RevokedAt = &now
		return nil
	})
}

// UpdateShareLink changes a link's label or expiry, or re-snapshots an
// active item link.
func (s *service) UpdateShareLink(ctx context.Context, actor Actor, in UpdateShareLinkInput) (ShareLink, error) {
	if in.ExpiresAt != nil && in.ClearExpiresAt {
		return ShareLink{}, invalid("expires_at", "not with clear_expires_at")
	}
	if in.Label != nil {
		if err := checkLen("label", *in.Label, 0, MaxShareLinkLabelLen); err != nil {
			return ShareLink{}, err
		}
	}
	if err := s.checkShareExpiry(in.ExpiresAt); err != nil {
		return ShareLink{}, err
	}
	return s.changeShareLink(ctx, actor, ShareLinkRef{ID: in.ID, ExpectedRevision: in.ExpectedRevision}, "change a share link", func(ctx context.Context, row *store.GtmShareLink, _ time.Time) error {
		if in.Label != nil {
			row.Label = strings.TrimSpace(*in.Label)
		}
		switch {
		case in.ExpiresAt != nil:
			row.ExpiresAt = utcPtr(in.ExpiresAt)
		case in.ClearExpiresAt:
			row.ExpiresAt = nil
		}
		if !in.Resnapshot {
			return nil
		}
		if ShareLinkStatus(row.Status) != ShareLinkActive || ShareTargetKind(row.TargetKind) != ShareTargetItem {
			return ErrShareLinkNotActive
		}
		item, err := s.store.GetItem(ctx, actor.OrgID, deref(row.ItemID))
		if err != nil {
			return s.notFound(ctx, err, "item", deref(row.ItemID))
		}
		return snapshotItem(row, item)
	})
}

// ListShareLinks lists the links to one item or one asset, newest first.
func (s *service) ListShareLinks(ctx context.Context, actor Actor, in ListShareLinksInput) (ListShareLinksResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListShareLinksResult{}, err
	}
	if (in.ItemID == "") == (in.AssetID == "") {
		return ListShareLinksResult{}, invalid("target", "exactly one of item_id and asset_id")
	}
	limit, offset, err := page(in.PageSize, in.PageToken, 50, 200)
	if err != nil {
		return ListShareLinksResult{}, err
	}
	rows, err := s.store.ListShareLinks(ctx, ShareLinkFilter{OrgID: actor.OrgID, ItemID: in.ItemID, AssetID: in.AssetID, Limit: limit, Offset: offset})
	if err != nil {
		return ListShareLinksResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := ListShareLinksResult{Links: make([]ShareLink, 0, len(rows)), NextPageToken: next}
	for _, r := range rows {
		out.Links = append(out.Links, s.shareLinkOut(r, ""))
	}
	return out, nil
}

// ListShareViews lists a link's recorded opens, newest first.
func (s *service) ListShareViews(ctx context.Context, actor Actor, in ListShareViewsInput) (ListShareViewsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListShareViewsResult{}, err
	}
	if err := checkID("link_id", in.LinkID); err != nil {
		return ListShareViewsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, 50, 200)
	if err != nil {
		return ListShareViewsResult{}, err
	}
	if _, err := s.store.GetShareLink(ctx, actor.OrgID, in.LinkID); err != nil {
		return ListShareViewsResult{}, s.notFound(ctx, err, "share link", in.LinkID)
	}
	rows, err := s.store.ListShareViews(ctx, actor.OrgID, in.LinkID, limit, offset)
	if err != nil {
		return ListShareViewsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := ListShareViewsResult{Views: make([]ShareView, 0, len(rows)), NextPageToken: next}
	for _, r := range rows {
		out.Views = append(out.Views, ShareView{ID: r.ID, LinkID: r.LinkID, ViewedAt: r.ViewedAt.UTC(), Kind: ShareViewKind(r.Kind), Client: ShareClient(r.Client)})
	}
	return out, nil
}

// OpenShare is the public page's read of a token: what the link serves,
// with the open recorded. It takes no actor; the link must be ACTIVE and
// unexpired, and its activator a live member of an org entitled to GTM
// (so a link stops when its org loses GTM or its activator leaves).
// Every refusal is the bare ErrNotFound.
func (s *service) OpenShare(ctx context.Context, in OpenShareInput) (SharedContent, error) {
	if s.store == nil || s.gate == nil || s.shareOrigin == "" || !ValidShareToken(in.Token) {
		return SharedContent{}, ErrNotFound
	}
	hash := ShareTokenHash(in.Token)
	row, err := s.store.ShareLinkByTokenHash(ctx, hash)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			s.log.ErrorContext(ctx, "gtm: reading a share link failed", "error", err)
			return SharedContent{}, err
		}
		return SharedContent{}, ErrNotFound
	}
	// The index found the row by its hash; compare the whole hash in
	// constant time anyway, so the answer never depends on how much of it
	// matched.
	if subtle.ConstantTimeCompare([]byte(row.TokenHash), []byte(hash)) != 1 || !shareLive(row, s.now()) {
		return SharedContent{}, ErrNotFound
	}
	ok, err := s.gate.Allowed(ctx, featuregate.GTM, row.ActivatedBy, row.OrgID)
	if err != nil || !ok {
		s.log.InfoContext(ctx, "gtm: share link refused: its org or activator no longer has GTM", "link_id", row.ID, "error", err)
		return SharedContent{}, ErrNotFound
	}
	out := SharedContent{
		Kind:          ShareTargetKind(row.TargetKind),
		PerRecipient:  row.RecipientContactID != nil || row.RecipientLabel != "",
		DeploymentOrg: slices.Contains(s.deploymentOrgs, row.OrgID),
		ExpiresAt:     utcPtr(row.ExpiresAt),
		AllowDownload: row.AllowDownload == nil || *row.AllowDownload,
	}
	kind := ShareViewPage
	switch out.Kind {
	case ShareTargetItem:
		if in.Kind == ShareViewDownload {
			return SharedContent{}, ErrNotFound
		}
		out.Title, out.BodyMD = row.SnapshotTitle, deref(row.SnapshotMd)
	case ShareTargetAsset:
		if s.assets == nil {
			return SharedContent{}, ErrAssetsUnavailable
		}
		asset, err := s.store.GetAsset(ctx, row.OrgID, deref(row.AssetID))
		if err != nil {
			return SharedContent{}, s.notFound(ctx, err, "asset", deref(row.AssetID))
		}
		if AssetStatus(asset.Status) != AssetReady {
			return SharedContent{}, ErrNotFound
		}
		ct := mediaType(asset.ContentType)
		out.Title, out.Filename, out.ContentType, out.Inline = asset.Filename, asset.Filename, ct, inlineAssetTypes[ct]
		if asset.SizeBytes != nil {
			out.SizeBytes = *asset.SizeBytes
		}
		if in.Kind == ShareViewDownload {
			if !out.AllowDownload && !out.Inline {
				return SharedContent{}, ErrNotFound
			}
			kind = ShareViewDownload
			if in.Record {
				if _, err := s.assets.Stat(ctx, asset.ObjectKey); err != nil {
					if errors.Is(err, ErrObjectNotFound) {
						s.log.WarnContext(ctx, "gtm: a shared asset's object is missing", "asset_id", asset.ID)
						return SharedContent{}, ErrAssetNotReady
					}
					s.log.ErrorContext(ctx, "gtm: checking a shared asset's object failed", "asset_id", asset.ID, "error", err)
					return SharedContent{}, ErrAssetStorageFailed
				}
				// Inline only, a link that may not download is never served
				// as an attachment; one that may is, for non-inline types.
				req, err := s.assets.PresignGet(ctx, asset.ObjectKey, GetOptions{Inline: out.Inline, ContentType: ct, Filename: asset.Filename})
				if err != nil {
					s.log.ErrorContext(ctx, "gtm: presigning a shared asset failed", "asset_id", asset.ID, "error", err)
					return SharedContent{}, ErrAssetStorageFailed
				}
				out.DownloadURL = req.URL
			}
		}
	default:
		return SharedContent{}, ErrNotFound
	}
	if in.Record {
		s.recordShareView(ctx, row, kind, in.Client)
	}
	return out, nil
}

// recordShareView records one open of row and, on its first counted one,
// tells its creator. A failure to record is logged, never the viewer's.
func (s *service) recordShareView(ctx context.Context, row *store.GtmShareLink, kind ShareViewKind, client ShareClient) {
	switch client {
	case ShareClientBrowser, ShareClientMailScanner, ShareClientLinkPreview, ShareClientOther:
	default:
		client = ShareClientOther
	}
	now := s.now()
	counted := client == ShareClientBrowser
	view := &store.GtmShareView{ID: ulid.Make().String(), OrgID: row.OrgID, LinkID: row.ID, ViewedAt: now, Kind: string(kind), Client: string(client)}
	ctx = context.WithoutCancel(ctx)
	first, err := s.store.RecordShareView(ctx, view, counted, MaxShareViewsStored)
	if err != nil {
		s.log.ErrorContext(ctx, "gtm: recording a share link view failed", "link_id", row.ID, "error", err)
		return
	}
	if !first || (row.NotifyOnView != nil && !*row.NotifyOnView) {
		return
	}
	// TODO(#4416): the first-view Inbox notice. Until the inbox NOTICE
	// items land, no ShareNotices is wired and the first view is only
	// recorded (first_viewed_at).
	if s.shareNotices == nil {
		return
	}
	fresh, err := s.store.GetShareLink(ctx, row.OrgID, row.ID)
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading a share link for its first-view notice failed", "link_id", row.ID, "error", err)
		return
	}
	if err := s.shareNotices.FirstView(ctx, s.shareLinkOut(fresh, "")); err != nil {
		s.log.WarnContext(ctx, "gtm: the first-view notice of a share link failed", "link_id", row.ID, "error", err)
	}
}
