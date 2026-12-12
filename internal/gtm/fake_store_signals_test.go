// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The signals half of fakeStore: gtm_signal_monitors and gtm_signals, with
// the tables' same-org links, the dedupe index and the retention sweep.

type fakeSignals struct {
	monitors map[string]*store.GtmSignalMonitor
	signals  map[string]*store.GtmSignal
}

func (f *fakeStore) sig() *fakeSignals {
	if f.signalsS == nil {
		f.signalsS = &fakeSignals{
			monitors: map[string]*store.GtmSignalMonitor{},
			signals:  map[string]*store.GtmSignal{},
		}
	}
	return f.signalsS
}

func (f *fakeStore) ListSignalMonitors(_ context.Context, orgID string, statuses []SignalMonitorStatus) ([]*store.GtmSignalMonitor, error) {
	var out []*store.GtmSignalMonitor
	for _, r := range f.sig().monitors {
		if r.OrgID == orgID && (len(statuses) == 0 || slices.Contains(statuses, SignalMonitorStatus(r.Status))) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (f *fakeStore) CountSignalMonitors(_ context.Context, orgID string) (int64, error) {
	var n int64
	for _, r := range f.sig().monitors {
		if r.OrgID == orgID {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) GetSignalMonitor(_ context.Context, orgID, id string) (*store.GtmSignalMonitor, error) {
	r, ok := f.sig().monitors[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) checkSignalMonitorLinks(row *store.GtmSignalMonitor) error {
	if row.CampaignID != nil {
		if c, ok := f.campaigns[*row.CampaignID]; !ok || c.OrgID != row.OrgID {
			return &LinkError{Field: "campaign_id"}
		}
	}
	return nil
}

func (f *fakeStore) CreateSignalMonitor(_ context.Context, row *store.GtmSignalMonitor) error {
	if err := f.checkSignalMonitorLinks(row); err != nil {
		return err
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.sig().monitors[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateSignalMonitor(_ context.Context, row *store.GtmSignalMonitor, expected int32) error {
	cur, ok := f.sig().monitors[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.checkSignalMonitorLinks(row); err != nil {
		return err
	}
	c := *row
	c.CreatedBy, c.CreatedByKind, c.CreatedAt, c.Revision = cur.CreatedBy, cur.CreatedByKind, cur.CreatedAt, expected+1
	f.sig().monitors[row.ID] = &c
	return nil
}

func (f *fakeStore) DeleteSignalMonitor(_ context.Context, orgID, id string) error {
	r, ok := f.sig().monitors[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.sig().monitors, id)
	for _, s := range f.sig().signals {
		if s.OrgID == orgID && deref(s.MonitorID) == id {
			s.MonitorID = nil
		}
	}
	return nil
}

func (f *fakeStore) ListSignals(_ context.Context, flt SignalFilter) ([]*store.GtmSignal, error) {
	var out []*store.GtmSignal
	for _, r := range f.sig().signals {
		switch {
		case r.OrgID != flt.OrgID,
			len(flt.Statuses) > 0 && !slices.Contains(flt.Statuses, SignalStatus(r.Status)),
			len(flt.Sources) > 0 && !slices.Contains(flt.Sources, SignalSource(r.Source)),
			flt.MonitorID != "" && deref(r.MonitorID) != flt.MonitorID,
			flt.MinScore != nil && (r.Score == nil || *r.Score < *flt.MinScore),
			flt.Since != nil && r.CreatedAt.Before(*flt.Since),
			flt.Undigested && r.DigestedAt != nil:
			continue
		}
		c := *r
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case (a.Score == nil) != (b.Score == nil):
			return a.Score != nil
		case a.Score != nil && *a.Score != *b.Score:
			return *a.Score > *b.Score
		case !a.CreatedAt.Equal(b.CreatedAt):
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID > b.ID
	})
	if flt.Offset > len(out) {
		return nil, nil
	}
	out = out[flt.Offset:]
	if flt.Limit > 0 && len(out) > flt.Limit {
		out = out[:flt.Limit]
	}
	return out, nil
}

func (f *fakeStore) CountSignals(_ context.Context, orgID string, status SignalStatus) (int64, error) {
	var n int64
	for _, r := range f.sig().signals {
		if r.OrgID == orgID && r.Status == string(status) {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) GetSignal(_ context.Context, orgID, id string) (*store.GtmSignal, error) {
	r, ok := f.sig().signals[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) FindSignal(_ context.Context, orgID string, source SignalSource, externalID string) (*store.GtmSignal, error) {
	for _, r := range f.sig().signals {
		if r.OrgID == orgID && r.Source == string(source) && r.ExternalID == externalID {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) StoredSignalIDs(_ context.Context, orgID string, source SignalSource, externalIDs []string) ([]string, error) {
	var out []string
	for _, r := range f.sig().signals {
		if r.OrgID == orgID && r.Source == string(source) && slices.Contains(externalIDs, r.ExternalID) {
			out = append(out, r.ExternalID)
		}
	}
	return out, nil
}

func (f *fakeStore) checkSignalLinks(row *store.GtmSignal) error {
	if row.MonitorID != nil {
		if m, ok := f.sig().monitors[*row.MonitorID]; !ok || m.OrgID != row.OrgID {
			return &LinkError{Field: "monitor_id"}
		}
	}
	if row.ContactID != nil {
		if c, ok := f.pr().contacts[*row.ContactID]; !ok || c.OrgID != row.OrgID {
			return &LinkError{Field: "contact_id"}
		}
	}
	if row.ItemID != nil {
		if it, ok := f.items[*row.ItemID]; !ok || it.OrgID != row.OrgID {
			return &LinkError{Field: "item_id"}
		}
	}
	return nil
}

func (f *fakeStore) InsertSignals(_ context.Context, rows []*store.GtmSignal) ([]string, error) {
	for _, row := range rows {
		if err := f.checkSignalLinks(row); err != nil {
			return nil, err
		}
	}
	var ids []string
	for _, row := range rows {
		if _, err := f.FindSignal(context.Background(), row.OrgID, SignalSource(row.Source), row.ExternalID); err == nil {
			continue
		}
		c := *row
		f.sig().signals[row.ID] = &c
		ids = append(ids, row.ID)
	}
	return ids, nil
}

func (f *fakeStore) UpdateSignal(_ context.Context, row *store.GtmSignal, expected int32) error {
	cur, ok := f.sig().signals[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.checkSignalLinks(row); err != nil {
		return err
	}
	if row.Status == string(SignalReplied) && row.RepliedURL == nil {
		return &ValidationError{Field: store.GtmSignalConstraintRepliedHasURL, Reason: "violates a constraint"}
	}
	cur.Status, cur.RepliedURL, cur.DecidedBy, cur.DecidedAt = row.Status, row.RepliedURL, row.DecidedBy, row.DecidedAt
	cur.DismissReason, cur.ContactID, cur.ItemID = row.DismissReason, row.ContactID, row.ItemID
	cur.UpdatedAt, cur.Revision = row.UpdatedAt, expected+1
	return nil
}

func (f *fakeStore) MarkSignalsDigested(_ context.Context, orgID string, ids []string, at time.Time) (int64, error) {
	var n int64
	for _, id := range ids {
		if r, ok := f.sig().signals[id]; ok && r.OrgID == orgID && r.DigestedAt == nil {
			r.DigestedAt = &at
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) SweepSignals(_ context.Context, orgID string, now time.Time) (SignalSweep, error) {
	var out SignalSweep
	for id, r := range f.sig().signals {
		if r.OrgID != orgID {
			continue
		}
		switch SignalStatus(r.Status) {
		case SignalBelowThreshold:
			if r.CreatedAt.Before(now.Add(-SignalBelowThresholdTTL)) {
				delete(f.sig().signals, id)
				out.Deleted++
			}
		case SignalDismissed:
			decided := r.CreatedAt
			if r.DecidedAt != nil {
				decided = *r.DecidedAt
			}
			if decided.Before(now.Add(-SignalDismissedTextTTL)) && (r.Excerpt != "" || r.Author != "" || r.DraftMd != "") {
				r.Excerpt, r.Author, r.DraftMd = "", "", ""
				r.Revision++
				r.UpdatedAt = now
				out.Stripped++
			}
		case SignalNew:
			if r.CreatedAt.Before(now.Add(-SignalNewTTL)) {
				at := now
				r.Status, r.DismissReason, r.DecidedBy, r.DecidedAt = string(SignalDismissed), SignalExpiredReason, "", &at
				r.Revision++
				r.UpdatedAt = now
				out.Expired++
			}
		}
	}
	return out, nil
}
