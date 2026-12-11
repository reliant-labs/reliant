// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The events half of fakeStore: gtm_events, gtm_event_contacts and
// gtm_event_sources, with the tables' same-org links, unique keys and
// cascades, and the event preferences on the settings row.

type fakeEvents struct {
	events   map[string]*store.GtmEvent
	contacts map[string]*store.GtmEventContact // by eventContactKey
	sources  map[string]*store.GtmEventSource
}

func (f *fakeStore) ev() *fakeEvents {
	if f.eventsS == nil {
		f.eventsS = &fakeEvents{
			events:   map[string]*store.GtmEvent{},
			contacts: map[string]*store.GtmEventContact{},
			sources:  map[string]*store.GtmEventSource{},
		}
	}
	return f.eventsS
}

func eventContactKey(orgID, eventID, contactID string) string {
	return orgID + "\x00" + eventID + "\x00" + contactID
}

var spaceRun = regexp.MustCompile(`\s+`)

// nameNorm is gtm_events.name_norm's expression.
func nameNorm(name string) string {
	return strings.ToLower(spaceRun.ReplaceAllString(strings.TrimSpace(name), " "))
}

func (f *fakeStore) PutEventPreferences(_ context.Context, row *store.GtmOrgSetting, expected int32) error {
	cur, ok := f.crm().settings[row.OrgID]
	switch {
	case expected == 0 && ok, expected != 0 && (!ok || cur.Revision != expected):
		return ErrRevisionConflict
	}
	c := store.GtmOrgSetting{OrgID: row.OrgID, CreatedAt: row.CreatedAt}
	if ok {
		c = *cur
	}
	c.EventHomeLabel, c.EventHomeCities = row.EventHomeLabel, slices.Clone(row.EventHomeCities)
	c.EventHomeLat, c.EventHomeLon, c.EventHomeRadiusKm = row.EventHomeLat, row.EventHomeLon, row.EventHomeRadiusKm
	c.EventHomeTimeZone, c.EventElsewhereRuleMd = row.EventHomeTimeZone, row.EventElsewhereRuleMd
	c.EventFlagships, c.EventTopics = slices.Clone(row.EventFlagships), slices.Clone(row.EventTopics)
	c.UpdatedBy, c.UpdatedAt, c.Revision = row.UpdatedBy, row.UpdatedAt, expected+1
	f.crm().settings[row.OrgID] = &c
	return nil
}

// --- events ---

func (f *fakeStore) checkEventLinks(row *store.GtmEvent) error {
	if row.CampaignID != nil {
		if c, ok := f.campaigns[*row.CampaignID]; !ok || c.OrgID != row.OrgID {
			return &LinkError{Field: "campaign_id"}
		}
	}
	if row.SourceID != nil {
		if s, ok := f.ev().sources[*row.SourceID]; !ok || s.OrgID != row.OrgID {
			return &LinkError{Field: "source_id"}
		}
	}
	if row.Placement == string(EventPlacementHighValue) && strings.TrimSpace(row.PlacementReason) == "" {
		return &ValidationError{Field: store.GtmEventConstraintHighValueHasReason, Reason: "violates a constraint"}
	}
	if row.EndsOn.Before(row.StartsOn) {
		return &ValidationError{Field: store.GtmEventConstraintDaysOrdered, Reason: "violates a constraint"}
	}
	return nil
}

// eventTaken reports a row other than id that holds row's name and day, or
// its source record.
func (f *fakeStore) eventTaken(row *store.GtmEvent) bool {
	for _, r := range f.ev().events {
		if r.OrgID != row.OrgID || r.ID == row.ID {
			continue
		}
		if nameNorm(r.Name) == nameNorm(row.Name) && sameDay(r.StartsOn, row.StartsOn) {
			return true
		}
		if row.SourceRef != "" && r.SourceKind == row.SourceKind && r.SourceRef == row.SourceRef {
			return true
		}
	}
	return false
}

func copyEvent(r *store.GtmEvent) *store.GtmEvent {
	c := *r
	n := nameNorm(r.Name)
	c.NameNorm = &n
	return &c
}

func (f *fakeStore) ListEvents(_ context.Context, flt EventFilter) ([]*store.GtmEvent, error) {
	var out []*store.GtmEvent
	for _, r := range f.ev().events {
		switch {
		case r.OrgID != flt.OrgID,
			len(flt.Statuses) > 0 && !slices.Contains(flt.Statuses, EventStatus(r.Status)),
			flt.From != nil && dateOf(r.EndsOn) < dateOf(*flt.From),
			flt.To != nil && dateOf(r.StartsOn) >= dateOf(*flt.To),
			!linkMatches(flt.CampaignID, r.CampaignID),
			flt.Placement != "" && r.Placement != string(flt.Placement),
			flt.CFPBefore != nil && (r.CfpDeadline == nil || dateOf(*r.CfpDeadline) >= dateOf(*flt.CFPBefore)):
			continue
		}
		out = append(out, copyEvent(r))
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if da, db := dateOf(a.StartsOn), dateOf(b.StartsOn); da != db {
			return da < db
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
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

func (f *fakeStore) GetEvent(_ context.Context, orgID, id string) (*store.GtmEvent, error) {
	r, ok := f.ev().events[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	return copyEvent(r), nil
}

func (f *fakeStore) GetEventsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmEvent, error) {
	all, _ := f.ListEvents(ctx, EventFilter{OrgID: orgID})
	var out []*store.GtmEvent
	for _, r := range all {
		if slices.Contains(ids, r.ID) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) FindEventBySourceRef(_ context.Context, orgID string, kind EventSourceKind, ref string) (*store.GtmEvent, error) {
	for _, r := range f.ev().events {
		if r.OrgID == orgID && r.SourceKind == string(kind) && r.SourceRef == ref {
			return copyEvent(r), nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) FindEventByNameDay(_ context.Context, orgID, name string, day time.Time) (*store.GtmEvent, error) {
	for _, r := range f.ev().events {
		if r.OrgID == orgID && nameNorm(r.Name) == nameNorm(name) && sameDay(r.StartsOn, day) {
			return copyEvent(r), nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) CreateEvent(_ context.Context, row *store.GtmEvent) error {
	if err := f.checkEventLinks(row); err != nil {
		return err
	}
	if f.eventTaken(row) {
		return ErrEventExists
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	if row.Revision == 0 {
		row.Revision = 1
	}
	f.ev().events[row.ID] = copyEvent(row)
	return nil
}

func (f *fakeStore) UpdateEvent(_ context.Context, row *store.GtmEvent, expected int32) error {
	cur, ok := f.ev().events[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.checkEventLinks(row); err != nil {
		return err
	}
	if f.eventTaken(row) {
		return ErrEventExists
	}
	c := copyEvent(row)
	// Never written by an update.
	c.SourceKind, c.SourceRef, c.CreatedBy, c.CreatedByKind, c.CreatedAt = cur.SourceKind, cur.SourceRef, cur.CreatedBy, cur.CreatedByKind, cur.CreatedAt
	c.Revision = expected + 1
	f.ev().events[row.ID] = c
	return nil
}

func (f *fakeStore) DeleteEvent(_ context.Context, orgID, id string) error {
	r, ok := f.ev().events[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.ev().events, id)
	for k, l := range f.ev().contacts {
		if l.OrgID == orgID && l.EventID == id {
			delete(f.ev().contacts, k)
		}
	}
	for _, it := range f.items {
		if it.OrgID == orgID && deref(it.EventID) == id {
			it.EventID = nil
		}
	}
	return nil
}

// --- event contacts ---

func (f *fakeStore) ListEventContacts(_ context.Context, flt EventContactFilter) ([]*store.GtmEventContact, error) {
	var out []*store.GtmEventContact
	for _, r := range f.ev().contacts {
		switch {
		case r.OrgID != flt.OrgID,
			flt.EventID != "" && r.EventID != flt.EventID,
			flt.ContactID != "" && r.ContactID != flt.ContactID,
			flt.FollowUpItemID != "" && deref(r.FollowUpItemID) != flt.FollowUpItemID:
			continue
		}
		c := *r
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.EventID != b.EventID {
			return a.EventID < b.EventID
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ContactID < b.ContactID
	})
	if flt.Offset >= len(out) {
		return nil, nil
	}
	out = out[flt.Offset:]
	if flt.Limit > 0 && len(out) > flt.Limit {
		out = out[:flt.Limit]
	}
	return out, nil
}

func (f *fakeStore) GetEventContact(_ context.Context, orgID, eventID, contactID string) (*store.GtmEventContact, error) {
	r, ok := f.ev().contacts[eventContactKey(orgID, eventID, contactID)]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) checkEventContactLinks(row *store.GtmEventContact) error {
	if e, ok := f.ev().events[row.EventID]; !ok || e.OrgID != row.OrgID {
		return &LinkError{Field: "event_id"}
	}
	if c, ok := f.pr().contacts[row.ContactID]; !ok || c.OrgID != row.OrgID {
		return &LinkError{Field: "contact_id"}
	}
	if row.FollowUpItemID != nil {
		if it, ok := f.items[*row.FollowUpItemID]; !ok || it.OrgID != row.OrgID {
			return &LinkError{Field: "follow_up_item_id"}
		}
	}
	return nil
}

func (f *fakeStore) CreateEventContact(_ context.Context, row *store.GtmEventContact) error {
	if err := f.checkEventContactLinks(row); err != nil {
		return err
	}
	k := eventContactKey(row.OrgID, row.EventID, row.ContactID)
	if _, ok := f.ev().contacts[k]; ok {
		return ErrRevisionConflict
	}
	c := *row
	if c.Revision == 0 {
		c.Revision = 1
	}
	if c.Role == "" {
		c.Role = string(EventRoleMet)
	}
	f.ev().contacts[k] = &c
	return nil
}

func (f *fakeStore) UpdateEventContact(_ context.Context, row *store.GtmEventContact, expected int32) error {
	k := eventContactKey(row.OrgID, row.EventID, row.ContactID)
	cur, ok := f.ev().contacts[k]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if err := f.checkEventContactLinks(row); err != nil {
		return err
	}
	cur.Role, cur.NoteMd, cur.FollowUpItemID, cur.UpdatedBy = row.Role, row.NoteMd, row.FollowUpItemID, row.UpdatedBy
	cur.UpdatedAt, cur.Revision = row.UpdatedAt, expected+1
	return nil
}

func (f *fakeStore) DeleteEventContact(_ context.Context, orgID, eventID, contactID string) (bool, error) {
	k := eventContactKey(orgID, eventID, contactID)
	if _, ok := f.ev().contacts[k]; !ok {
		return false, nil
	}
	delete(f.ev().contacts, k)
	return true, nil
}

// unlinkEventContact is the contact cascade: a deleted contact's event
// links go.
func (f *fakeStore) unlinkEventContact(orgID, contactID string) {
	for k, l := range f.ev().contacts {
		if l.OrgID == orgID && l.ContactID == contactID {
			delete(f.ev().contacts, k)
		}
	}
}

// --- event sources ---

func (f *fakeStore) ListEventSources(_ context.Context, orgID string) ([]*store.GtmEventSource, error) {
	var out []*store.GtmEventSource
	for _, r := range f.ev().sources {
		if r.OrgID == orgID {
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

func (f *fakeStore) GetEventSource(_ context.Context, orgID, id string) (*store.GtmEventSource, error) {
	r, ok := f.ev().sources[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CountEventSources(_ context.Context, orgID string) (int64, error) {
	var n int64
	for _, r := range f.ev().sources {
		if r.OrgID == orgID {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) sourceURLTaken(row *store.GtmEventSource) bool {
	for _, r := range f.ev().sources {
		if r.OrgID == row.OrgID && r.ID != row.ID && r.URL == row.URL {
			return true
		}
	}
	return false
}

func checkFakeSource(row *store.GtmEventSource) error {
	if !strings.HasPrefix(row.URL, "https://") {
		return &ValidationError{Field: store.GtmEventSourceConstraintURLHTTPS, Reason: "violates a constraint"}
	}
	if (row.Source == string(ChannelSourceSeed)) != (row.CreatedBy == "") {
		return &ValidationError{Field: store.GtmEventSourceConstraintCreator, Reason: "violates a constraint"}
	}
	return nil
}

func (f *fakeStore) putSource(row *store.GtmEventSource) {
	c := *row
	if c.Enabled == nil {
		on := true
		c.Enabled = &on
	}
	if c.Revision == 0 {
		c.Revision = 1
	}
	f.ev().sources[row.ID] = &c
}

func (f *fakeStore) SeedEventSources(_ context.Context, rows []*store.GtmEventSource) error {
	for _, row := range rows {
		if err := checkFakeSource(row); err != nil {
			return err
		}
		if !f.sourceURLTaken(row) {
			f.putSource(row)
		}
	}
	return nil
}

func (f *fakeStore) CreateEventSource(_ context.Context, row *store.GtmEventSource) error {
	if err := checkFakeSource(row); err != nil {
		return err
	}
	if f.sourceURLTaken(row) {
		return ErrEventSourceExists
	}
	f.putSource(row)
	return nil
}

func (f *fakeStore) UpdateEventSource(_ context.Context, row *store.GtmEventSource, expected int32) error {
	cur, ok := f.ev().sources[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	if !strings.HasPrefix(row.URL, "https://") {
		return &ValidationError{Field: store.GtmEventSourceConstraintURLHTTPS, Reason: "violates a constraint"}
	}
	if f.sourceURLTaken(row) {
		return ErrEventSourceExists
	}
	cur.Kind, cur.URL, cur.Label, cur.Enabled, cur.UpdatedBy = row.Kind, row.URL, row.Label, row.Enabled, row.UpdatedBy
	cur.UpdatedAt, cur.Revision = row.UpdatedAt, expected+1
	return nil
}

func (f *fakeStore) RecordEventSourceRead(_ context.Context, orgID, id string, read EventSourceRead) error {
	r, ok := f.ev().sources[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	at := read.At
	r.LastReadAt, r.LastCount, r.LastError = &at, read.Count, read.Error
	return nil
}

func (f *fakeStore) DeleteEventSource(_ context.Context, orgID, id string) error {
	r, ok := f.ev().sources[id]
	if !ok || r.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.ev().sources, id)
	for _, e := range f.ev().events {
		if e.OrgID == orgID && deref(e.SourceID) == id {
			e.SourceID = nil
		}
	}
	return nil
}
