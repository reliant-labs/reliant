// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/store"
)

// The social-publications half of fakeStore: gtm_publications by id, with
// the table's same-org links, its one-live-row index and its record CHECKs.

func (f *fakeStore) publications() map[string]*store.GtmPublication {
	if f.pubs == nil {
		f.pubs = map[string]*store.GtmPublication{}
	}
	return f.pubs
}

func livePublication(r *store.GtmPublication) bool {
	return r.Status == string(PublicationHeld) || r.Status == string(PublicationPublished)
}

func (f *fakeStore) HoldPublication(_ context.Context, row *store.GtmPublication) error {
	if it, ok := f.items[row.ItemID]; !ok || it.OrgID != row.OrgID {
		return &LinkError{Field: "item_id"}
	}
	if ch, ok := f.r2().channels[row.ChannelID]; !ok || ch.OrgID != row.OrgID {
		return &LinkError{Field: "channel_id"}
	}
	if row.ConnectionID == "" && row.Source != string(PublicationSourceCompose) && row.Source != string(PublicationSourceHostedBlog) {
		return &ValidationError{Field: store.GtmPublicationConstraintConnectionIDCheck, Reason: "violates a constraint"}
	}
	for _, r := range f.publications() {
		if r.OrgID == row.OrgID && r.ItemID == row.ItemID && r.ChannelID == row.ChannelID && livePublication(r) {
			return ErrRevisionConflict
		}
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	row.Status = string(PublicationHeld)
	c := *row
	f.publications()[row.ID] = &c
	return nil
}

func (f *fakeStore) heldPublication(orgID, id, hash string) (*store.GtmPublication, error) {
	r, ok := f.publications()[id]
	if !ok || r.OrgID != orgID || r.ApprovalHash != hash || r.Status != string(PublicationHeld) {
		return nil, ErrRevisionConflict
	}
	return r, nil
}

func (f *fakeStore) RecordPublished(_ context.Context, orgID, id, hash string, rec PublicationRecord) error {
	r, err := f.heldPublication(orgID, id, hash)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(rec.PostURL, "https://") {
		return &ValidationError{Field: store.GtmPublicationConstraintPostURLCheck, Reason: "violates a constraint"}
	}
	if rec.ExternalPostID == "" && rec.ResolvedBy == "" && r.Source != string(PublicationSourceCompose) {
		return &ValidationError{Field: store.GtmPublicationConstraintPublishedHasRecord, Reason: "violates a constraint"}
	}
	at, url := rec.At, rec.PostURL
	r.Status, r.ExternalPostID, r.PostURL, r.PublishedAt, r.UpdatedAt = string(PublicationPublished), rec.ExternalPostID, &url, &at, at
	r.ResolvedBy = rec.ResolvedBy
	if rec.ResolvedBy != "" {
		r.Source = string(PublicationSourceResolved)
	}
	return nil
}

func (f *fakeStore) ReleasePublication(_ context.Context, orgID, id, hash string, rel PublicationRelease) error {
	r, err := f.heldPublication(orgID, id, hash)
	if err != nil {
		return err
	}
	r.Status, r.FailureCode, r.ResolvedBy, r.UpdatedAt = string(PublicationNotPublished), rel.FailureCode, rel.ResolvedBy, rel.At
	return nil
}

func (f *fakeStore) LivePublication(_ context.Context, orgID, itemID, channelID string) (*store.GtmPublication, error) {
	for _, r := range f.publications() {
		if r.OrgID == orgID && r.ItemID == itemID && r.ChannelID == channelID && livePublication(r) {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) ListPublications(_ context.Context, orgID, itemID string, limit int) ([]*store.GtmPublication, error) {
	var out []*store.GtmPublication
	for _, r := range f.publications() {
		if r.OrgID == orgID && r.ItemID == itemID {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
