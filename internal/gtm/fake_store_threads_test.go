// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The email-threads half of fakeStore.

type fakeThreads struct {
	// messages are gtm_email_messages, by org then Gmail message id.
	messages map[string]map[string]*store.GtmEmailMessage
	// failPut, when set, is every PutEmailMessages's error.
	failPut error
}

func (f *fakeStore) threads() *fakeThreads {
	if f.threadsS == nil {
		f.threadsS = &fakeThreads{messages: map[string]map[string]*store.GtmEmailMessage{}}
	}
	return f.threadsS
}

func (f *fakeStore) PutEmailMessages(_ context.Context, rows []*store.GtmEmailMessage) (int, error) {
	t := f.threads()
	if t.failPut != nil {
		return 0, t.failPut
	}
	n := 0
	for _, r := range rows {
		if it, ok := f.items[r.ItemID]; !ok || it.OrgID != r.OrgID {
			return n, &LinkError{Field: "item_id"}
		}
		org := t.messages[r.OrgID]
		if org == nil {
			org = map[string]*store.GtmEmailMessage{}
			t.messages[r.OrgID] = org
		}
		if have, ok := org[r.GmailMessageID]; ok {
			if have.Rfc822MessageID == "" && r.Rfc822MessageID != "" && have.ItemID == r.ItemID {
				have.Rfc822MessageID = r.Rfc822MessageID
				n++
			}
			continue
		}
		c := *r
		org[r.GmailMessageID] = &c
		n++
	}
	return n, nil
}

func (f *fakeStore) HeldEmailMessageIDs(_ context.Context, orgID string, gmailIDs []string) ([]string, error) {
	var out []string
	for _, id := range gmailIDs {
		if _, ok := f.threads().messages[orgID][id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (f *fakeStore) ListEmailMessages(_ context.Context, orgID, itemID string, limit int) ([]*store.GtmEmailMessage, error) {
	var out []*store.GtmEmailMessage
	for _, m := range f.threads().messages[orgID] {
		if m.ItemID == itemID {
			c := *m
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].SentAt.Equal(out[j].SentAt) {
			return out[i].SentAt.Before(out[j].SentAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (f *fakeStore) ListThreadMessages(_ context.Context, orgID, threadID string, limit int) ([]*store.GtmEmailMessage, error) {
	var out []*store.GtmEmailMessage
	for _, m := range f.threads().messages[orgID] {
		if it, ok := f.items[m.ItemID]; ok && it.OrgID == orgID && threadID != "" && it.GmailThreadID == threadID {
			c := *m
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].SentAt.Equal(out[j].SentAt) {
			return out[i].SentAt.Before(out[j].SentAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (f *fakeStore) RecordMessageRFC822ID(_ context.Context, orgID, gmailMessageID, rfc822ID string) error {
	if m, ok := f.threads().messages[orgID][gmailMessageID]; ok && m.Rfc822MessageID == "" {
		m.Rfc822MessageID = rfc822ID
	}
	return nil
}

func (f *fakeStore) sentItem(orgID, itemID string) *store.GtmItem {
	it, ok := f.items[itemID]
	if !ok || it.OrgID != orgID {
		return nil
	}
	return it
}

func (f *fakeStore) RecordSendConnection(_ context.Context, orgID, id, hash, conn string) error {
	it := f.sentItem(orgID, id)
	if it == nil || hash == "" || it.ApprovalHash != hash {
		return ErrRevisionConflict
	}
	it.GmailConnectionID = conn
	return nil
}

func (f *fakeStore) ListSentItemsInThread(_ context.Context, orgID, threadID, sentBy string) ([]*store.GtmItem, error) {
	var out []*store.GtmItem
	for _, it := range f.items {
		if it.OrgID == orgID && it.GmailThreadID == threadID && it.SentBy == sentBy && ItemStatus(it.Status) == ItemSent {
			c := *it
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].SentAt.Equal(*out[j].SentAt) {
			return out[i].SentAt.Before(*out[j].SentAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (f *fakeStore) RecordThreadID(_ context.Context, orgID, itemID, threadID string) error {
	if it := f.sentItem(orgID, itemID); it != nil && ItemStatus(it.Status) == ItemSent && it.GmailThreadID == "" {
		it.GmailThreadID = threadID
	}
	return nil
}

func (f *fakeStore) SetItemReplyState(_ context.Context, orgID, itemID string, needs bool, last *time.Time) error {
	it := f.sentItem(orgID, itemID)
	if it == nil {
		return ErrNotFound
	}
	it.NeedsResponse, it.LastInboundAt = needs, last
	return nil
}

func (f *fakeStore) DismissItemResponse(_ context.Context, orgID, itemID, by string, at time.Time) error {
	it := f.sentItem(orgID, itemID)
	if it == nil || ItemStatus(it.Status) != ItemSent {
		return ErrNotFound
	}
	it.NeedsResponse, it.ResponseDismissedAt, it.ResponseDismissedBy = false, &at, by
	return nil
}
