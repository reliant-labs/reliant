// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/store"
)

// The prospects half of fakeStore: accounts, contacts and campaign
// contacts, with the real store's unique keys and cascades.

type fakeProspects struct {
	accounts map[string]*store.GtmAccount
	contacts map[string]*store.GtmContact
	// links is keyed org \x00 campaign \x00 contact.
	links map[string]*store.GtmCampaignContact
}

func (f *fakeStore) pr() *fakeProspects {
	if f.pros == nil {
		f.pros = &fakeProspects{
			accounts: map[string]*store.GtmAccount{},
			contacts: map[string]*store.GtmContact{},
			links:    map[string]*store.GtmCampaignContact{},
		}
	}
	return f.pros
}

func linkKey(orgID, campaignID, contactID string) string {
	return orgID + "\x00" + campaignID + "\x00" + contactID
}

func sameFold(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func (f *fakeStore) ListAccounts(_ context.Context, flt AccountFilter) ([]*store.GtmAccount, error) {
	q := strings.ToLower(flt.Search)
	return sortedPage(f.pr().accounts, func(r *store.GtmAccount) bool {
		return r.OrgID == flt.OrgID && (q == "" || strings.Contains(strings.ToLower(r.Name), q) || strings.Contains(r.Domain, q))
	}, func(r *store.GtmAccount) string { return r.ID }, flt.Limit, flt.Offset), nil
}

func (f *fakeStore) GetAccount(_ context.Context, orgID, id string) (*store.GtmAccount, error) {
	r, ok := f.pr().accounts[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) GetAccountsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmAccount, error) {
	var out []*store.GtmAccount
	for _, id := range ids {
		if r, err := f.GetAccount(ctx, orgID, id); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) GetContactsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmContact, error) {
	var out []*store.GtmContact
	for _, id := range ids {
		if r, err := f.GetContact(ctx, orgID, id); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) GetAccountByDomain(_ context.Context, orgID, domain string) (*store.GtmAccount, error) {
	for _, r := range f.pr().accounts {
		if r.OrgID == orgID && r.Domain == domain && domain != "" {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) FindAccountByName(_ context.Context, orgID, name string) (*store.GtmAccount, error) {
	rows := sortedPage(f.pr().accounts, func(r *store.GtmAccount) bool {
		return r.OrgID == orgID && r.Domain == "" && sameFold(r.Name, name)
	}, func(r *store.GtmAccount) string { return r.ID }, 1, 0)
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows[0], nil
}

func (f *fakeStore) CreateAccount(ctx context.Context, row *store.GtmAccount) error {
	if row.Domain != "" {
		if _, err := f.GetAccountByDomain(ctx, row.OrgID, row.Domain); err == nil {
			return ErrAccountExists
		}
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.pr().accounts[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateAccount(ctx context.Context, row *store.GtmAccount, expected int32) error {
	cur, ok := f.pr().accounts[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if other, err := f.GetAccountByDomain(ctx, row.OrgID, row.Domain); err == nil && other.ID != row.ID {
		return ErrAccountExists
	}
	c := *row
	c.Revision = expected + 1
	f.pr().accounts[row.ID] = &c
	return nil
}

func (f *fakeStore) ListContacts(_ context.Context, flt ContactFilter) ([]*store.GtmContact, error) {
	q := strings.ToLower(flt.Search)
	return sortedPage(f.pr().contacts, func(r *store.GtmContact) bool {
		if r.OrgID != flt.OrgID {
			return false
		}
		if flt.CampaignID != "" {
			l, ok := f.pr().links[linkKey(r.OrgID, flt.CampaignID, r.ID)]
			if !ok || (flt.Status != "" && l.Status != string(flt.Status)) {
				return false
			}
		}
		return (flt.Segment == nil || r.Segment == *flt.Segment) &&
			(flt.AccountID == "" || deref(r.AccountID) == flt.AccountID) &&
			(flt.SourceRef == "" || r.SourceRef == flt.SourceRef) &&
			(q == "" || strings.Contains(strings.ToLower(r.Name), q) || strings.Contains(r.Email, q) || strings.Contains(strings.ToLower(r.Title), q))
	}, func(r *store.GtmContact) string { return r.ID }, flt.Limit, flt.Offset), nil
}

func (f *fakeStore) GetContact(_ context.Context, orgID, id string) (*store.GtmContact, error) {
	r, ok := f.pr().contacts[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) GetContactByEmail(_ context.Context, orgID, email string) (*store.GtmContact, error) {
	for _, r := range f.pr().contacts {
		if r.OrgID == orgID && r.Email == email && email != "" {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) FindContactBySourceRef(_ context.Context, orgID string, source ProspectSource, ref string) (*store.GtmContact, error) {
	rows := sortedPage(f.pr().contacts, func(r *store.GtmContact) bool {
		return r.OrgID == orgID && r.Source == string(source) && r.SourceRef == ref && ref != ""
	}, func(r *store.GtmContact) string { return r.ID }, 1, 0)
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows[0], nil
}

func (f *fakeStore) FindContactByName(_ context.Context, orgID, accountID, name string) (*store.GtmContact, error) {
	rows := sortedPage(f.pr().contacts, func(r *store.GtmContact) bool {
		return r.OrgID == orgID && deref(r.AccountID) == accountID && sameFold(r.Name, name)
	}, func(r *store.GtmContact) string { return r.ID }, 1, 0)
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows[0], nil
}

func (f *fakeStore) checkContact(ctx context.Context, row *store.GtmContact) error {
	if row.AccountID != nil {
		if _, err := f.GetAccount(ctx, row.OrgID, *row.AccountID); err != nil {
			return &LinkError{Field: "account_id"}
		}
	}
	if row.Email != "" {
		if other, err := f.GetContactByEmail(ctx, row.OrgID, row.Email); err == nil && other.ID != row.ID {
			return ErrContactExists
		}
	}
	// The unique source key leaves out a marked duplicate.
	if row.SourceRef != "" && row.SourceRefDuplicateOf == nil {
		for _, r := range f.pr().contacts {
			if r.ID != row.ID && r.OrgID == row.OrgID && r.Source == row.Source && r.SourceRef == row.SourceRef && r.SourceRefDuplicateOf == nil {
				return ErrContactSourceRefExists
			}
		}
	}
	return nil
}

func (f *fakeStore) CreateContact(ctx context.Context, row *store.GtmContact) error {
	if err := f.checkContact(ctx, row); err != nil {
		return err
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.pr().contacts[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateContact(ctx context.Context, row *store.GtmContact, expected int32) error {
	cur, ok := f.pr().contacts[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.checkContact(ctx, row); err != nil {
		return err
	}
	c := *row
	c.Revision = expected + 1
	f.pr().contacts[row.ID] = &c
	return nil
}

// DeleteContact cascades to the contact's campaign rows and unlinks its
// items, as the foreign keys do.
func (f *fakeStore) DeleteContact(_ context.Context, orgID, id string) error {
	r, ok := f.pr().contacts[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.pr().contacts, id)
	for k, l := range f.pr().links {
		if l.OrgID == orgID && l.ContactID == id {
			delete(f.pr().links, k)
		}
	}
	for _, it := range f.items {
		if it.OrgID == orgID && deref(it.ContactID) == id {
			it.ContactID = nil
		}
	}
	f.unlinkEventContact(orgID, id)
	return nil
}

func (f *fakeStore) GetCampaignContact(_ context.Context, orgID, campaignID, contactID string) (*store.GtmCampaignContact, error) {
	r, ok := f.pr().links[linkKey(orgID, campaignID, contactID)]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) ListCampaignContacts(_ context.Context, orgID, campaignID string, contactIDs []string) ([]*store.GtmCampaignContact, error) {
	var out []*store.GtmCampaignContact
	for _, r := range f.pr().links {
		if r.OrgID == orgID && r.CampaignID == campaignID && slices.Contains(contactIDs, r.ContactID) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ContactID < out[j].ContactID })
	return out, nil
}

// CreateCampaignContact refuses a campaign or contact the org does not
// have, as the composite foreign keys do.
func (f *fakeStore) CreateCampaignContact(ctx context.Context, row *store.GtmCampaignContact) error {
	if c, ok := f.campaigns[row.CampaignID]; !ok || c.OrgID != row.OrgID {
		return &LinkError{Field: "campaign_id"}
	}
	if _, err := f.GetContact(ctx, row.OrgID, row.ContactID); err != nil {
		return &LinkError{Field: "contact_id"}
	}
	k := linkKey(row.OrgID, row.CampaignID, row.ContactID)
	if _, ok := f.pr().links[k]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.pr().links[k] = &c
	return nil
}

func (f *fakeStore) UpdateCampaignContact(_ context.Context, row *store.GtmCampaignContact, expected int32) error {
	k := linkKey(row.OrgID, row.CampaignID, row.ContactID)
	cur, ok := f.pr().links[k]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.pr().links[k] = &c
	return nil
}

func (f *fakeStore) CampaignContactCounts(_ context.Context, orgID, campaignID string) ([]ContactCount, error) {
	agg := map[ProspectStatus]int{}
	for _, r := range f.pr().links {
		if r.OrgID == orgID && r.CampaignID == campaignID {
			agg[ProspectStatus(r.Status)]++
		}
	}
	var out []ContactCount
	for st, n := range agg {
		out = append(out, ContactCount{Status: st, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Status < out[j].Status })
	return out, nil
}
