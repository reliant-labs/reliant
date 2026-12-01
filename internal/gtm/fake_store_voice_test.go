// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The voice half of fakeStore: style guides, angles, their proof links and
// campaign angle picks, org-scoped and revision-checked like the real ones.

type fakeVoice struct {
	guides         map[string]*store.GtmStyleGuide
	angles         map[string]*store.GtmAngle
	angleClaims    map[string][]*store.GtmAngleClaim // by angle id
	campaignAngles map[string]*store.GtmCampaignAngle
}

func (f *fakeStore) voice() *fakeVoice {
	if f.voiceS == nil {
		f.voiceS = &fakeVoice{
			guides:         map[string]*store.GtmStyleGuide{},
			angles:         map[string]*store.GtmAngle{},
			angleClaims:    map[string][]*store.GtmAngleClaim{},
			campaignAngles: map[string]*store.GtmCampaignAngle{},
		}
	}
	return f.voiceS
}

func guideKey(orgID string, scope StyleScope, ref string) string {
	return orgID + "|" + string(scope) + "|" + ref
}

func (f *fakeStore) ListStyleGuides(_ context.Context, orgID string, scope StyleScope, limit int) ([]*store.GtmStyleGuide, error) {
	var out []*store.GtmStyleGuide
	for _, g := range f.voice().guides {
		if g.OrgID == orgID && (scope == "" || g.Scope == string(scope)) {
			c := *g
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scope+out[i].ScopeRef < out[j].Scope+out[j].ScopeRef })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) GetStyleGuide(_ context.Context, orgID string, scope StyleScope, ref string) (*store.GtmStyleGuide, error) {
	g, ok := f.voice().guides[guideKey(orgID, scope, ref)]
	if !ok {
		return nil, ErrNotFound
	}
	c := *g
	return &c, nil
}

func (f *fakeStore) CreateStyleGuide(_ context.Context, row *store.GtmStyleGuide) error {
	k := guideKey(row.OrgID, StyleScope(row.Scope), row.ScopeRef)
	if _, ok := f.voice().guides[k]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.voice().guides[k] = &c
	return nil
}

func (f *fakeStore) UpdateStyleGuide(_ context.Context, row *store.GtmStyleGuide, expected int32) error {
	k := guideKey(row.OrgID, StyleScope(row.Scope), row.ScopeRef)
	cur, ok := f.voice().guides[k]
	if !ok || cur.ID != row.ID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.voice().guides[k] = &c
	return nil
}

func (f *fakeStore) ListAngles(_ context.Context, orgID string, status AngleStatus, limit int) ([]*store.GtmAngle, error) {
	var out []*store.GtmAngle
	for _, a := range f.voice().angles {
		if a.OrgID == orgID && (status == "" || a.Status == string(status)) {
			c := *a
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) CountAngles(_ context.Context, orgID string) (int64, error) {
	var n int64
	for _, a := range f.voice().angles {
		if a.OrgID == orgID {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) GetAngle(_ context.Context, orgID, id string) (*store.GtmAngle, error) {
	a, ok := f.voice().angles[id]
	if !ok || a.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *a
	return &c, nil
}

func (f *fakeStore) CreateAngle(_ context.Context, row *store.GtmAngle) error {
	for _, a := range f.voice().angles {
		if a.OrgID == row.OrgID && a.Key == row.Key {
			return ErrAngleExists
		}
	}
	c := *row
	f.voice().angles[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateAngle(_ context.Context, row *store.GtmAngle, expected int32) error {
	cur, ok := f.voice().angles[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Key = cur.Key
	c.Revision = expected + 1
	f.voice().angles[row.ID] = &c
	return nil
}

func (f *fakeStore) ListAngleClaims(_ context.Context, orgID string, angleIDs []string) ([]*store.GtmAngleClaim, error) {
	var out []*store.GtmAngleClaim
	ids := slices.Clone(angleIDs)
	slices.Sort(ids)
	for _, id := range ids {
		for _, l := range f.voice().angleClaims[id] {
			if l.OrgID == orgID {
				c := *l
				out = append(out, &c)
			}
		}
	}
	return out, nil
}

func (f *fakeStore) ReplaceAngleClaims(_ context.Context, orgID, angleID string, rows []*store.GtmAngleClaim) error {
	for _, r := range rows {
		if c, ok := f.claims[r.ClaimID]; !ok || c.OrgID != orgID {
			return &LinkError{Field: "claim_ids"}
		}
	}
	f.voice().angleClaims[angleID] = slices.Clone(rows)
	return nil
}

func (f *fakeStore) ListClaimsByID(_ context.Context, orgID string, ids []string) ([]*store.GtmClaim, error) {
	var out []*store.GtmClaim
	for _, id := range ids {
		if c, ok := f.claims[id]; ok && c.OrgID == orgID {
			cc := *c
			out = append(out, &cc)
		}
	}
	return out, nil
}

func (f *fakeStore) GetCampaignAngle(_ context.Context, orgID, campaignID, segment string) (*store.GtmCampaignAngle, error) {
	r, ok := f.voice().campaignAngles[orgID+"|"+campaignID+"|"+segment]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateCampaignAngle(_ context.Context, row *store.GtmCampaignAngle) error {
	k := row.OrgID + "|" + row.CampaignID + "|" + row.Segment
	if _, ok := f.voice().campaignAngles[k]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.voice().campaignAngles[k] = &c
	return nil
}

func (f *fakeStore) UpdateCampaignAngle(_ context.Context, row *store.GtmCampaignAngle, expected int32) error {
	k := row.OrgID + "|" + row.CampaignID + "|" + row.Segment
	cur, ok := f.voice().campaignAngles[k]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.voice().campaignAngles[k] = &c
	return nil
}

func (f *fakeStore) DeleteCampaignAngle(_ context.Context, orgID, campaignID, segment string, expected int32) error {
	k := orgID + "|" + campaignID + "|" + segment
	cur, ok := f.voice().campaignAngles[k]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	delete(f.voice().campaignAngles, k)
	return nil
}
