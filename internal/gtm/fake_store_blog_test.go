// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The hosted blog half of fakeStore: gtm_blogs by org, and the hosted blog
// reads of gtm_publications.

func (f *fakeStore) WithBlogPublishLock(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (f *fakeStore) SnapshotBlogPost(_ context.Context, p *store.GtmPublication, title, body string) error {
	if f.blogSnapshots == nil {
		f.blogSnapshots = map[string]BlogPost{}
	}
	f.blogSnapshots[p.ID] = BlogPost{Title: title, BodyMD: body}
	return nil
}

func (f *fakeStore) blogRows() map[string]*store.GtmBlog {
	if f.blogs == nil {
		f.blogs = map[string]*store.GtmBlog{}
	}
	return f.blogs
}

func (f *fakeStore) GetBlog(_ context.Context, orgID string) (*store.GtmBlog, error) {
	r, ok := f.blogRows()[orgID]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateBlog(_ context.Context, row *store.GtmBlog) error {
	if _, ok := f.blogRows()[row.OrgID]; ok {
		return ErrRevisionConflict
	}
	if ch, ok := f.r2().channels[deref(row.ChannelID)]; row.ChannelID != nil && (!ok || ch.OrgID != row.OrgID) {
		return &LinkError{Field: "channel_id"}
	}
	c := *row
	f.blogRows()[row.OrgID] = &c
	return nil
}

func (f *fakeStore) UpdateBlog(_ context.Context, row *store.GtmBlog, expected int32) error {
	cur, ok := f.blogRows()[row.OrgID]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	cur.Title, cur.Description, cur.Author, cur.ChannelID = row.Title, row.Description, row.Author, row.ChannelID
	cur.ContentVersion, cur.UpdatedBy, cur.UpdatedAt, cur.Revision = row.ContentVersion, row.UpdatedBy, row.UpdatedAt, expected+1
	return nil
}

func (f *fakeStore) BumpBlogContent(_ context.Context, orgID string, at time.Time) (int64, error) {
	cur, ok := f.blogRows()[orgID]
	if !ok {
		return 0, ErrNotFound
	}
	cur.ContentVersion++
	cur.UpdatedAt = at
	return cur.ContentVersion, nil
}

func (f *fakeStore) RecordBlogPublish(_ context.Context, orgID string, version int64, site BlogSite, at time.Time) error {
	cur, ok := f.blogRows()[orgID]
	if !ok {
		return ErrNotFound
	}
	cur.PublishedVersion = max(cur.PublishedVersion, min(version, cur.ContentVersion))
	cur.SiteProject, cur.SiteEnvironment, cur.SiteEnvironmentID, cur.ReleaseDigest = site.Project, site.Environment, site.EnvironmentID, site.ReleaseDigest
	if site.Hostname != "" {
		cur.Hostname = site.Hostname
	}
	cur.CustomDomain, cur.LastPublishedAt, cur.LastPublishError = site.CustomDomain, &at, ""
	return nil
}

func (f *fakeStore) RecordBlogPublishError(_ context.Context, orgID, code string, _ time.Time) error {
	cur, ok := f.blogRows()[orgID]
	if !ok {
		return ErrNotFound
	}
	cur.LastPublishError = code
	return nil
}

func (f *fakeStore) SetBlogAddress(_ context.Context, orgID string, site BlogSite, _ time.Time) (bool, error) {
	cur, ok := f.blogRows()[orgID]
	if !ok || (cur.Hostname == site.Hostname && cur.CustomDomain == site.CustomDomain) {
		return false, nil
	}
	cur.Hostname, cur.CustomDomain = site.Hostname, site.CustomDomain
	if site.Project != "" {
		cur.SiteProject = site.Project
	}
	cur.ContentVersion++
	return true, nil
}

func (f *fakeStore) ListBlogPosts(_ context.Context, orgID string, also []string) ([]BlogPost, error) {
	var out []BlogPost
	for _, p := range f.publications() {
		if p.OrgID != orgID || p.IntegrationKind != HostedBlogIntegration {
			continue
		}
		if p.Status != string(PublicationPublished) && (p.Status != string(PublicationHeld) || !slices.Contains(also, p.ID)) {
			continue
		}
		snapshot, ok := f.blogSnapshots[p.ID]
		if !ok {
			continue
		}
		at := p.HeldAt
		switch {
		case p.PublishedAt != nil:
			at = *p.PublishedAt
		case p.PublishAt != nil:
			at = *p.PublishAt
		}
		out = append(out, BlogPost{PublicationID: p.ID, ItemID: p.ItemID, Slug: p.ExternalPostID, Title: snapshot.Title, BodyMD: snapshot.BodyMD, PublishedAt: at})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublishedAt.After(out[j].PublishedAt) })
	return out, nil
}

func (f *fakeStore) BlogSlugTaken(_ context.Context, orgID, slug string) (bool, error) {
	for _, p := range f.publications() {
		if p.OrgID == orgID && p.IntegrationKind == HostedBlogIntegration && p.ExternalPostID == slug && livePublication(p) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) ListDueBlogHolds(_ context.Context, orgID string, now time.Time) ([]*store.GtmPublication, error) {
	var out []*store.GtmPublication
	for _, p := range f.publications() {
		if p.OrgID == orgID && p.IntegrationKind == HostedBlogIntegration && p.Status == string(PublicationHeld) && p.PublishAt != nil && !p.PublishAt.After(now) {
			c := *p
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeStore) WithdrawPublication(_ context.Context, orgID, id string, at time.Time) error {
	p, ok := f.publications()[id]
	if !ok || p.OrgID != orgID || !livePublication(p) {
		return ErrRevisionConflict
	}
	p.Status, p.UpdatedAt = string(PublicationWithdrawn), at
	return nil
}

func (f *fakeStore) ListBlogReady(_ context.Context, orgID, channelID string, limit int) ([]BlogReadyPost, error) {
	var out []BlogReadyPost
	for _, it := range f.items {
		if it.OrgID != orgID || deref(it.ChannelID) != channelID || it.Format != string(FormatLongPost) ||
			(it.Status != string(ItemApproved) && it.Status != string(ItemScheduled)) {
			continue
		}
		live := false
		for _, p := range f.publications() {
			live = live || (p.OrgID == orgID && p.ItemID == it.ID && p.ChannelID == channelID && livePublication(p))
		}
		if !live {
			out = append(out, BlogReadyPost{ItemID: it.ID, Title: it.Title, Revision: it.Revision, ScheduledAt: it.ScheduledAt})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
