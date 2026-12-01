// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// fakeAuto is the auto-approve tables of fakeStore.
type fakeAuto struct {
	settings     map[string]*store.GtmAutoSetting
	rules        map[string]*store.GtmAutoRule
	suppressions map[string]*store.GtmSuppression // org + "\x00" + entry
	actions      map[string]*store.GtmAutoAction
	grants       map[string]*store.GtmAutoSendGrant // org, run, call
	// lockHook, when set, runs as LockAutoSettings is called: a test's
	// stand-in for whatever another transaction commits in between.
	lockHook func()
	locks    int
}

func newFakeAuto() *fakeAuto {
	return &fakeAuto{
		settings:     map[string]*store.GtmAutoSetting{},
		rules:        map[string]*store.GtmAutoRule{},
		suppressions: map[string]*store.GtmSuppression{},
		actions:      map[string]*store.GtmAutoAction{},
		grants:       map[string]*store.GtmAutoSendGrant{},
	}
}

func (f *fakeStore) AutoHoldItemSend(_ context.Context, orgID, id string, revision int32, hash string, at time.Time) error {
	r, ok := f.items[id]
	if !ok || r.OrgID != orgID || r.Revision != revision || r.ApprovalHash != "" ||
		(r.Status != string(ItemApproved) && r.Status != string(ItemReview)) {
		return ErrRevisionConflict
	}
	r.Status, r.ApprovalHash, r.UpdatedAt = string(ItemApproved), hash, at
	return nil
}

func (f *fakeStore) GetAutoSettings(_ context.Context, orgID string) (*store.GtmAutoSetting, error) {
	if r, ok := f.auto.settings[orgID]; ok {
		c := *r
		return &c, nil
	}
	return &store.GtmAutoSetting{OrgID: orgID, HourlyCap: DefaultAutoHourlyCap, DailyCap: DefaultAutoDailyCap}, nil
}

func (f *fakeStore) LockAutoSettings(ctx context.Context, orgID string) (*store.GtmAutoSetting, error) {
	f.auto.locks++
	if f.auto.lockHook != nil {
		f.auto.lockHook()
	}
	return f.GetAutoSettings(ctx, orgID)
}

func (f *fakeStore) PutAutoSettings(_ context.Context, row *store.GtmAutoSetting) error {
	c := *row
	c.Revision = 1
	if cur, ok := f.auto.settings[row.OrgID]; ok {
		c.Revision = cur.Revision + 1
	}
	f.auto.settings[row.OrgID] = &c
	return nil
}

func (f *fakeStore) ListAutoRules(_ context.Context, orgID string, kind AutoRuleKind) ([]*store.GtmAutoRule, error) {
	var out []*store.GtmAutoRule
	for _, r := range f.auto.rules {
		if r.OrgID == orgID && (kind == "" || r.Kind == string(kind)) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeStore) GetAutoRule(_ context.Context, orgID, id string) (*store.GtmAutoRule, error) {
	r, ok := f.auto.rules[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateAutoRule(_ context.Context, row *store.GtmAutoRule) error {
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.auto.rules[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateAutoRule(_ context.Context, row *store.GtmAutoRule, expected int32) error {
	cur, ok := f.auto.rules[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Kind = cur.Kind
	c.Revision = expected + 1
	f.auto.rules[row.ID] = &c
	return nil
}

func (f *fakeStore) PauseAutoRule(_ context.Context, orgID, id string, revision int32, at time.Time, itemID, reason string) error {
	r, ok := f.auto.rules[id]
	if !ok || r.OrgID != orgID || r.Revision != revision {
		return ErrNotFound
	}
	c := *r
	c.Enabled = false
	c.Revision++
	c.UpdatedAt = at
	c.PausedReason, c.PausedItemID, c.PausedAt = reason, itemID, &at
	f.auto.rules[id] = &c
	return nil
}

func (f *fakeStore) RecordSentFrom(_ context.Context, orgID, id, from, note string) error {
	if err := f.failRecordSentFrom; err != nil {
		return err
	}
	r, ok := f.items[id]
	if !ok || r.OrgID != orgID || r.Status != string(ItemSent) {
		return ErrNotFound
	}
	r.SentFrom, r.SentNote = from, note
	return nil
}

func (f *fakeStore) DeleteAutoRule(_ context.Context, orgID, id string) error {
	r, ok := f.auto.rules[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.auto.rules, id)
	return nil
}

func (f *fakeStore) ListSuppressions(_ context.Context, orgID string, limit int) ([]*store.GtmSuppression, error) {
	var out []*store.GtmSuppression
	for _, r := range f.auto.suppressions {
		if r.OrgID == orgID {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Entry < out[j].Entry })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) AddSuppression(_ context.Context, row *store.GtmSuppression) error {
	k := row.OrgID + "\x00" + row.Entry
	if _, ok := f.auto.suppressions[k]; !ok {
		c := *row
		f.auto.suppressions[k] = &c
	}
	return nil
}

func (f *fakeStore) RemoveSuppression(_ context.Context, orgID, entry string) error {
	k := orgID + "\x00" + entry
	if _, ok := f.auto.suppressions[k]; !ok {
		return ErrNotFound
	}
	delete(f.auto.suppressions, k)
	return nil
}

func (f *fakeStore) CreateAutoAction(_ context.Context, row *store.GtmAutoAction) error {
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.auto.actions[row.ID] = &c
	return nil
}

func (f *fakeStore) SettleAutoAction(_ context.Context, orgID, id string, outcome AutoActionOutcome, gmailMessageID string, at time.Time) error {
	r, ok := f.auto.actions[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	r.Outcome, r.UpdatedAt = string(outcome), at
	if gmailMessageID != "" {
		r.GmailMessageID = gmailMessageID
	}
	return nil
}

func (f *fakeStore) ListAutoActions(_ context.Context, orgID string, since time.Time, limit int) ([]*store.GtmAutoAction, error) {
	var out []*store.GtmAutoAction
	for _, r := range f.auto.actions {
		if r.OrgID == orgID && !r.CreatedAt.Before(since) {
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
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) CountAutoSends(_ context.Context, orgID string, since time.Time) (int, error) {
	n := 0
	for _, r := range f.auto.actions {
		if r.OrgID == orgID && r.Action == string(AutoActionSend) && r.Outcome != string(AutoOutcomeNotSent) && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func grantKey(org, run, call string) string { return org + "\x00" + run + "\x00" + call }

func (f *fakeStore) PutAutoSendGrant(_ context.Context, row *store.GtmAutoSendGrant) error {
	c := *row
	f.auto.grants[grantKey(row.OrgID, row.RunID, row.ToolCallID)] = &c
	return nil
}

func (f *fakeStore) GetAutoSendGrant(_ context.Context, orgID, runID, toolCallID string) (*store.GtmAutoSendGrant, error) {
	r, ok := f.auto.grants[grantKey(orgID, runID, toolCallID)]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) PruneAutoSendGrants(_ context.Context, orgID string, before time.Time, limit int) (int, error) {
	n := 0
	for k, g := range f.auto.grants {
		if n < limit && g.OrgID == orgID && g.CreatedAt.Before(before) {
			delete(f.auto.grants, k)
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) LatestAutoSend(_ context.Context, orgID, itemID, contentHash string) (*store.GtmAutoAction, error) {
	var latest *store.GtmAutoAction
	for _, r := range f.sendActions(orgID) {
		if r.ItemID == itemID && r.ContentHash == contentHash {
			latest = r
		}
	}
	if latest == nil {
		return nil, ErrNotFound
	}
	c := *latest
	return &c, nil
}

// sendActions is the org's SEND audit rows, oldest first.
func (f *fakeStore) sendActions(orgID string) []*store.GtmAutoAction {
	var out []*store.GtmAutoAction
	for _, r := range f.auto.actions {
		if r.OrgID == orgID && r.Action == string(AutoActionSend) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b *store.GtmAutoAction) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}
