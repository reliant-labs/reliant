// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"slices"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The CRM sync half of fakeStore: the outbox, the connectors and the org
// settings, with the real store's org scoping and checks.

type fakeCRM struct {
	outbox     []*store.GtmCrmOutbox
	connectors map[string]*store.GtmCrmConnector
	settings   map[string]*store.GtmOrgSetting
}

func (f *fakeStore) crm() *fakeCRM {
	if f.crmS == nil {
		f.crmS = &fakeCRM{connectors: map[string]*store.GtmCrmConnector{}, settings: map[string]*store.GtmOrgSetting{}}
	}
	return f.crmS
}

func (f *fakeStore) CreateCRMOutbox(_ context.Context, row *store.GtmCrmOutbox) error {
	c := *row
	c.Payload = slices.Clone(row.Payload)
	f.crm().outbox = append(f.crm().outbox, &c)
	return nil
}

func (f *fakeStore) ListCRMOutbox(_ context.Context, orgID string, status CRMOutboxStatus, limit, offset int) ([]*store.GtmCrmOutbox, error) {
	var out []*store.GtmCrmOutbox
	for _, r := range f.crm().outbox {
		if r.OrgID == orgID && r.Status == string(status) {
			c := *r
			out = append(out, &c)
		}
	}
	if offset >= len(out) {
		return nil, nil
	}
	out = out[offset:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) GetCRMOutbox(_ context.Context, orgID, id string) (*store.GtmCrmOutbox, error) {
	for _, r := range f.crm().outbox {
		if r.OrgID == orgID && r.ID == id {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) SettleCRMOutbox(_ context.Context, row *store.GtmCrmOutbox, from CRMOutboxStatus, attempts int32) error {
	for i, r := range f.crm().outbox {
		if r.OrgID == row.OrgID && r.ID == row.ID {
			if r.Status != string(from) || r.Attempts != attempts {
				return ErrRevisionConflict
			}
			c := *row
			f.crm().outbox[i] = &c
			return nil
		}
	}
	return ErrRevisionConflict
}

func (f *fakeStore) HasPendingCRMOutbox(_ context.Context, orgID string, kind CRMOutboxKind, contactID string) (bool, error) {
	for _, r := range f.crm().outbox {
		if r.OrgID == orgID && r.Kind == string(kind) && deref(r.ContactID) == contactID && r.Status == string(CRMPending) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) ListCRMOutboxFor(_ context.Context, orgID string, status CRMOutboxStatus, contactID, accountID string, limit int) ([]*store.GtmCrmOutbox, error) {
	var out []*store.GtmCrmOutbox
	for _, r := range f.crm().outbox {
		if r.OrgID != orgID || r.Status != string(status) {
			continue
		}
		match := false
		switch {
		case contactID != "":
			match = deref(r.ContactID) == contactID
		case accountID != "":
			match = deref(r.AccountID) == accountID
			if c, ok := f.pr().contacts[deref(r.ContactID)]; ok && c.OrgID == orgID && deref(c.AccountID) == accountID {
				match = true
			}
		}
		if match && len(out) < limit {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeStore) SetContactCRMID(_ context.Context, orgID, id, system, crmID string) error {
	r, ok := f.pr().contacts[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	r.CrmSystem, r.CrmID = system, crmID
	return nil
}

func (f *fakeStore) SetAccountCRMID(_ context.Context, orgID, id, system, crmID string) error {
	r, ok := f.pr().accounts[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	r.CrmSystem, r.CrmID = system, crmID
	return nil
}

func (f *fakeStore) ListCRMConnectors(_ context.Context, orgID string) ([]*store.GtmCrmConnector, error) {
	var out []*store.GtmCrmConnector
	for _, r := range f.crm().connectors {
		if r.OrgID == orgID {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeStore) GetCRMConnector(_ context.Context, orgID, id string) (*store.GtmCrmConnector, error) {
	r, ok := f.crm().connectors[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) GetEnabledCRMConnector(_ context.Context, orgID string) (*store.GtmCrmConnector, error) {
	for _, r := range f.crm().connectors {
		if r.OrgID == orgID && r.Enabled {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

// crmConflict reports whether row's name, seed key or enabled flag clashes
// with another of its org's connectors.
func (f *fakeStore) crmConflict(row *store.GtmCrmConnector) error {
	for _, r := range f.crm().connectors {
		if r.OrgID != row.OrgID || r.ID == row.ID {
			continue
		}
		switch {
		case r.Name == row.Name:
			return ErrCRMConnectorExists
		case row.SeedKey != "" && r.SeedKey == row.SeedKey:
			return ErrCRMConnectorExists
		case r.Enabled && row.Enabled:
			return ErrRevisionConflict
		}
	}
	return nil
}

func (f *fakeStore) SeedCRMConnector(_ context.Context, row *store.GtmCrmConnector) error {
	if f.crmConflict(row) != nil {
		return nil
	}
	c := *row
	f.crm().connectors[row.ID] = &c
	return nil
}

func (f *fakeStore) RefreshSeededCRMConnector(_ context.Context, row *store.GtmCrmConnector) error {
	for _, r := range f.crm().connectors {
		if r.OrgID == row.OrgID && r.SeedKey == row.SeedKey && r.Source == string(CRMConnectorSeed) && r.SeedVersion < row.SeedVersion {
			r.Name, r.Kind, r.ServerOrIntegration, r.CrmSystem = row.Name, row.Kind, row.ServerOrIntegration, row.CrmSystem
			r.Mapping, r.InstructionsMd, r.SeedVersion, r.Revision = row.Mapping, row.InstructionsMd, row.SeedVersion, r.Revision+1
		}
	}
	return nil
}

func (f *fakeStore) CreateCRMConnector(_ context.Context, row *store.GtmCrmConnector) error {
	if err := f.crmConflict(row); err != nil {
		return err
	}
	c := *row
	f.crm().connectors[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateCRMConnector(_ context.Context, row *store.GtmCrmConnector, expected int32) error {
	cur, ok := f.crm().connectors[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.crmConflict(row); err != nil {
		return err
	}
	c := *row
	c.Revision = expected + 1
	f.crm().connectors[row.ID] = &c
	return nil
}

func (f *fakeStore) SetCRMConnectorSetupState(_ context.Context, orgID, id string, state json.RawMessage) error {
	r, ok := f.crm().connectors[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	r.SetupState = slices.Clone(state)
	return nil
}

func (f *fakeStore) DisableOtherCRMConnectors(_ context.Context, orgID, keepID string) error {
	for _, r := range f.crm().connectors {
		if r.OrgID == orgID && r.ID != keepID && r.Enabled {
			r.Enabled, r.Revision = false, r.Revision+1
		}
	}
	return nil
}

func (f *fakeStore) GetOrgSettings(_ context.Context, orgID string) (*store.GtmOrgSetting, error) {
	r, ok := f.crm().settings[orgID]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) PutOrgSettings(_ context.Context, row *store.GtmOrgSetting, expected int32) error {
	cur, ok := f.crm().settings[row.OrgID]
	switch {
	case expected == 0 && ok, expected != 0 && (!ok || cur.Revision != expected):
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	// The settings write names its columns: the event preferences
	// (PutEventPreferences') are kept.
	if ok {
		c.EventHomeLabel, c.EventHomeCities, c.EventHomeLat, c.EventHomeLon = cur.EventHomeLabel, cur.EventHomeCities, cur.EventHomeLat, cur.EventHomeLon
		c.EventHomeRadiusKm, c.EventHomeTimeZone, c.EventElsewhereRuleMd = cur.EventHomeRadiusKm, cur.EventHomeTimeZone, cur.EventElsewhereRuleMd
		c.EventFlagships, c.EventTopics = cur.EventFlagships, cur.EventTopics
	}
	f.crm().settings[row.OrgID] = &c
	return nil
}
