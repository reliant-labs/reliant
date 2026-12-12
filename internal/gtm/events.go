// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
)

// Events (research/gtm/phase4/design-events.md): conferences, meetups and
// other gatherings, the people met there, the feeds the event finder reads,
// and the org's event preferences.
//
// GTM never registers anyone, pays or submits a form: every status past
// SUGGESTED is a person's marker. An agent:
//   - creates SUGGESTED events (UpsertEvent, SaveEvents);
//   - edits a SUGGESTED event whole, and on any other only its notes,
//     audience fit, fit reason, cost note and size note;
//   - moves SUGGESTED to SKIPPED, with a reason, and nothing else;
//   - links contacts to an event, with notes and their follow-up item;
//   - never adds, changes or deletes a source (a URL the finder fetches is
//     an egress decision), deletes an event or unlinks a contact.
//
// FOLLOWED_UP is also set by the email send (markSent): when the last MET
// contact of an ATTENDED event has its follow-up SENT.

var (
	eventStatuses   = []EventStatus{EventSuggested, EventConsidering, EventRegistered, EventAttended, EventFollowedUp, EventSkipped}
	eventPlacements = []EventPlacement{EventPlacementHome, EventPlacementFlagship, EventPlacementHighValue, EventPlacementOnline, EventPlacementUnknown}
	eventRoles      = []EventContactRole{EventRoleMet, EventRoleSpeaker, EventRoleOrganizer, EventRoleSponsor}
	eventKinds      = []EventSourceKind{EventSourcePerson, EventSourceConfsTech, EventSourceICal, EventSourceRSS, EventSourceWeb}
	feedKinds       = []EventSourceKind{EventSourceConfsTech, EventSourceICal, EventSourceRSS}

	topicPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
)

// ErrEventSourceSeeded is a delete of a seeded event source
// (FailedPrecondition): it comes back from the topics, so disable it, or
// change the topics, instead.
var ErrEventSourceSeeded = svcerr.FailedPrecondition("a seeded event source comes back from the topics: disable it, or change the topics, instead")

// confsTechURL is a confs.tech topic file of a year (MIT-licensed data).
func confsTechURL(topic string, year int) string {
	return fmt.Sprintf("https://raw.githubusercontent.com/tech-conferences/conference-data/main/conferences/%d/%s.json", year, topic)
}

// confsTechYear is the year in a confs.tech topic file's URL; 0 for
// another URL.
func confsTechYear(u string) int {
	var year int
	var topic string
	if _, err := fmt.Sscanf(u, "https://raw.githubusercontent.com/tech-conferences/conference-data/main/conferences/%d/%s", &year, &topic); err != nil {
		return 0
	}
	return year
}

// asDate is t's calendar day at 00:00 UTC.
func asDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func datePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := asDate(*t)
	return &d
}

// --- reads ---

// ListEvents lists the org's events by first day, then name.
func (s *service) ListEvents(ctx context.Context, actor Actor, in ListEventsInput) (ListEventsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListEventsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultEventPageSize, MaxEventPageSize)
	if err != nil {
		return ListEventsResult{}, err
	}
	for _, st := range in.Statuses {
		if !slices.Contains(eventStatuses, st) {
			return ListEventsResult{}, invalid("statuses", "unknown status")
		}
	}
	if in.Placement != "" && !slices.Contains(eventPlacements, in.Placement) {
		return ListEventsResult{}, invalid("placement", "unknown placement")
	}
	from, to := datePtr(in.From), datePtr(in.To)
	if from != nil && to != nil && !from.Before(*to) {
		return ListEventsResult{}, invalid("to", "must be after from")
	}
	rows, err := s.store.ListEvents(ctx, EventFilter{
		OrgID: actor.OrgID, Statuses: in.Statuses, From: from, To: to, CampaignID: in.CampaignID,
		Placement: in.Placement, CFPBefore: datePtr(in.CFPBefore), Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListEventsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, eventFromRow(r))
	}
	return ListEventsResult{Events: out, NextPageToken: next}, nil
}

// GetEvent returns an event with its contacts and the ids of its items.
func (s *service) GetEvent(ctx context.Context, actor Actor, id string) (EventDetail, error) {
	if err := s.admit(ctx, actor); err != nil {
		return EventDetail{}, err
	}
	if err := checkID("id", id); err != nil {
		return EventDetail{}, err
	}
	row, err := s.store.GetEvent(ctx, actor.OrgID, id)
	if err != nil {
		return EventDetail{}, s.notFound(ctx, err, "event", id)
	}
	contacts, err := s.eventContacts(ctx, actor.OrgID, EventContactFilter{OrgID: actor.OrgID, EventID: id, Limit: MaxEventContactsPerEvent})
	if err != nil {
		return EventDetail{}, err
	}
	items, err := s.store.ListItems(ctx, ItemFilter{OrgID: actor.OrgID, EventID: &id, Limit: MaxEventItems})
	if err != nil {
		return EventDetail{}, err
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return EventDetail{Event: eventFromRow(row), Contacts: contacts, ItemIDs: ids}, nil
}

// allEventContacts reads every page, independently of the display batch size.
func (s *service) allEventContacts(ctx context.Context, f EventContactFilter) ([]*store.GtmEventContact, error) {
	f.Limit, f.Offset = MaxEventContactsPerEvent, 0
	var rows []*store.GtmEventContact
	for {
		page, err := s.store.ListEventContacts(ctx, f)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) < f.Limit {
			return rows, nil
		}
		f.Offset += len(page)
	}
}

// eventContacts reads the links f matches with their contacts' names.
func (s *service) eventContacts(ctx context.Context, orgID string, f EventContactFilter) ([]EventContact, error) {
	rows, err := s.allEventContacts(ctx, f)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ContactID)
	}
	people, err := s.store.GetContactsByID(ctx, orgID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*store.GtmContact, len(people))
	for _, p := range people {
		byID[p.ID] = p
	}
	out := make([]EventContact, 0, len(rows))
	for _, r := range rows {
		out = append(out, eventContactFromRow(r, byID[r.ContactID]))
	}
	return out, nil
}

// --- writes ---

// checkEventFields is an event's field rule: what the table's CHECKs hold,
// as InvalidArgument naming the field.
func checkEventFields(f *EventFields) error {
	f.Name = strings.Join(strings.Fields(f.Name), " ")
	f.City, f.Country, f.Venue = strings.TrimSpace(f.City), strings.TrimSpace(f.Country), strings.TrimSpace(f.Venue)
	if f.StartsOn.IsZero() {
		return invalid("starts_on", "required")
	}
	f.StartsOn = asDate(f.StartsOn)
	if f.EndsOn == nil {
		f.EndsOn = &f.StartsOn
	}
	f.EndsOn, f.CFPDeadline = datePtr(f.EndsOn), datePtr(f.CFPDeadline)
	f.StartsAt, f.EndsAt = utcPtr(f.StartsAt), utcPtr(f.EndsAt)
	if f.Placement == "" {
		f.Placement = EventPlacementUnknown
	}
	checks := []error{
		checkLen("name", f.Name, 1, maxEventNameLen),
		checkLen("city", f.City, 0, maxEventPlaceLen),
		checkLen("country", f.Country, 0, maxEventCountryLen),
		checkLen("venue", f.Venue, 0, maxEventVenueLen),
		checkURL("url", f.URL),
		checkLen("cost_note", f.CostNote, 0, maxEventNoteLen),
		checkLen("placement_reason", f.PlacementReason, 0, maxEventReasonLen),
		checkLen("fit_reason", f.FitReason, 0, maxEventReasonLen),
		checkLen("size_note", f.SizeNote, 0, maxEventNoteLen),
		checkURL("cfp_url", f.CFPURL),
		checkLen("notes_md", f.NotesMD, 0, maxEventNotesLen),
	}
	switch {
	case f.EndsOn.Before(f.StartsOn):
		checks = append(checks, invalid("ends_on", "on or after starts_on"))
	case f.StartsAt != nil && f.EndsAt != nil && f.EndsAt.Before(*f.StartsAt):
		checks = append(checks, invalid("ends_at", "on or after starts_at"))
	case (f.Latitude == nil) != (f.Longitude == nil):
		checks = append(checks, invalid("latitude", "latitude and longitude come together"))
	case f.Latitude != nil && (math.IsNaN(*f.Latitude) || *f.Latitude < -90 || *f.Latitude > 90):
		checks = append(checks, invalid("latitude", "-90 to 90"))
	case f.Longitude != nil && (math.IsNaN(*f.Longitude) || *f.Longitude < -180 || *f.Longitude > 180):
		checks = append(checks, invalid("longitude", "-180 to 180"))
	case f.CostMinor != nil && *f.CostMinor < 0:
		checks = append(checks, invalid("cost_minor", "0 or more"))
	case f.CostMinor != nil && f.Currency == "":
		checks = append(checks, invalid("currency", "a cost needs its currency"))
	case f.Currency != "" && !currencyCode.MatchString(f.Currency):
		checks = append(checks, invalid("currency", "an ISO 4217 code, e.g. USD"))
	case !slices.Contains(eventPlacements, f.Placement):
		checks = append(checks, invalid("placement", "unknown placement"))
	case f.Placement == EventPlacementHighValue && strings.TrimSpace(f.PlacementReason) == "":
		checks = append(checks, invalid("placement_reason", "a high-value event needs its reason"))
	case f.AudienceFit != nil && (math.IsNaN(*f.AudienceFit) || *f.AudienceFit < 0 || *f.AudienceFit > 1):
		checks = append(checks, invalid("audience_fit", "0 to 1"))
	}
	return firstErr(checks...)
}

// writeEventFields puts f on row.
func writeEventFields(row *store.GtmEvent, f EventFields) {
	row.Name, row.StartsOn, row.EndsOn, row.StartsAt, row.EndsAt = f.Name, f.StartsOn, *f.EndsOn, f.StartsAt, f.EndsAt
	row.Online, row.City, row.Country, row.Venue = f.Online, f.City, f.Country, f.Venue
	row.Latitude, row.Longitude, row.URL = f.Latitude, f.Longitude, f.URL
	row.CostMinor, row.Currency, row.CostNote = f.CostMinor, f.Currency, f.CostNote
	row.Placement, row.PlacementReason = string(f.Placement), f.PlacementReason
	row.AudienceFit, row.FitReason, row.SizeNote = f.AudienceFit, f.FitReason, f.SizeNote
	row.CfpURL, row.CfpDeadline = f.CFPURL, f.CFPDeadline
	row.CampaignID, row.NotesMd = strPtrOrNil(f.CampaignID), f.NotesMD
}

// eventPersonFields is what only a person changes on an event past
// SUGGESTED: everything but its notes, fit, fit reason, cost note and
// size note.
func eventPersonFields(r *store.GtmEvent) string {
	f := func(p *float64) string {
		if p == nil {
			return ""
		}
		return fmt.Sprint(*p)
	}
	t := func(p *time.Time) string {
		if p == nil {
			return ""
		}
		return p.UTC().Format(time.RFC3339Nano)
	}
	cost := ""
	if r.CostMinor != nil {
		cost = fmt.Sprint(*r.CostMinor)
	}
	return strings.Join([]string{
		r.Name, dateOf(r.StartsOn), dateOf(r.EndsOn), t(r.StartsAt), t(r.EndsAt), fmt.Sprint(r.Online),
		r.City, r.Country, r.Venue, f(r.Latitude), f(r.Longitude), r.URL, cost, r.Currency,
		r.Placement, r.PlacementReason, r.CfpURL, t(r.CfpDeadline), deref(r.CampaignID),
	}, "\x00")
}

// UpsertEvent creates an event or replaces one at the revision read.
func (s *service) UpsertEvent(ctx context.Context, actor Actor, in UpsertEventInput) (UpsertEventResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertEventResult{}, err
	}
	if err := firstErr(checkEventFields(&in.EventFields), checkLen("source_ref", in.SourceRef, 0, maxEventRefLen)); err != nil {
		return UpsertEventResult{}, err
	}
	var out UpsertEventResult
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkCampaignLink(ctx, actor.OrgID, in.CampaignID); err != nil {
			return err
		}
		now := s.now()
		by := actor.writtenBy()
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 creates an event")
			}
			row, err := newEventRow(actor, in, now)
			if err != nil {
				return err
			}
			if err := s.store.CreateEvent(ctx, row); err != nil {
				return err
			}
			out.Created = true
			return s.readEvent(ctx, actor.OrgID, row.ID, &out.Event)
		}
		if err := checkRevision(in.ExpectedRevision); err != nil {
			return err
		}
		row, err := s.store.GetEvent(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "event", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		before := eventPersonFields(row)
		writeEventFields(row, in.EventFields)
		if !actor.Person() && EventStatus(row.Status) != EventSuggested && eventPersonFields(row) != before {
			return personOnly("change an event that is " + statusName(row.Status, "GTM_EVENT_STATUS_") +
				" beyond its notes, fit, cost note and size note")
		}
		row.UpdatedBy, row.UpdatedByKind, row.UpdatedAt = actor.UserID, string(by), now
		if err := s.writeEvent(ctx, row, in.ExpectedRevision); err != nil {
			return err
		}
		return s.readEvent(ctx, actor.OrgID, row.ID, &out.Event)
	})
	return out, err
}

// newEventRow is a new event of in's, for actor: an agent's is SUGGESTED.
func newEventRow(actor Actor, in UpsertEventInput, now time.Time) (*store.GtmEvent, error) {
	status := in.Status
	switch {
	case status == "" && actor.Person():
		status = EventConsidering
	case status == "":
		status = EventSuggested
	case !slices.Contains(eventStatuses, status):
		return nil, invalid("status", "unknown status")
	case !actor.Person() && status != EventSuggested:
		return nil, personOnly("create an event that is not suggested")
	}
	kind := in.SourceKind
	switch {
	case kind == "":
		kind = EventSourcePerson
	case !slices.Contains(eventKinds, kind):
		return nil, invalid("source_kind", "unknown source kind")
	}
	if kind == EventSourcePerson && in.SourceRef != "" {
		return nil, invalid("source_ref", "only an event from a source has a source_ref")
	}
	by := string(actor.writtenBy())
	row := &store.GtmEvent{
		ID: ulid.Make().String(), OrgID: actor.OrgID, Status: string(status), SourceKind: string(kind), SourceRef: in.SourceRef,
		CreatedBy: actor.UserID, CreatedByKind: by, UpdatedBy: actor.UserID, UpdatedByKind: by,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if status != EventSuggested && status != EventConsidering {
		row.StatusChangedBy, row.StatusChangedByKind, row.StatusChangedAt = actor.UserID, by, &now
	}
	writeEventFields(row, in.EventFields)
	return row, nil
}

func (s *service) writeEvent(ctx context.Context, row *store.GtmEvent, expected int32) error {
	if err := s.store.UpdateEvent(ctx, row, expected); err != nil {
		return s.writeErr(err, row.ID, expected, func() (int32, error) {
			cur, err := s.store.GetEvent(ctx, row.OrgID, row.ID)
			if err != nil {
				return 0, err
			}
			return cur.Revision, nil
		})
	}
	return nil
}

func (s *service) readEvent(ctx context.Context, orgID, id string, out *Event) error {
	stored, err := s.store.GetEvent(ctx, orgID, id)
	if err != nil {
		return s.notFound(ctx, err, "event", id)
	}
	*out = eventFromRow(stored)
	return nil
}

// SetEventStatus moves an event's status. A person's marker; an agent only
// moves SUGGESTED to SKIPPED, with a reason.
func (s *service) SetEventStatus(ctx context.Context, actor Actor, in SetEventStatusInput) (Event, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Event{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision),
		checkLen("reason", in.Reason, 0, maxEventReasonLen)); err != nil {
		return Event{}, err
	}
	if !slices.Contains(eventStatuses, in.Status) {
		return Event{}, invalid("status", "unknown status")
	}
	var out Event
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetEvent(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "event", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if !actor.Person() {
			switch {
			case EventStatus(row.Status) != EventSuggested || in.Status != EventSkipped:
				return personOnly("set an event's status to " + statusName(string(in.Status), "GTM_EVENT_STATUS_") +
					": an agent only skips a suggestion")
			case strings.TrimSpace(in.Reason) == "":
				return invalid("reason", "say why the suggestion is skipped")
			}
		}
		now := s.now()
		by := string(actor.writtenBy())
		row.Status, row.StatusReason = string(in.Status), strings.TrimSpace(in.Reason)
		row.StatusChangedBy, row.StatusChangedByKind, row.StatusChangedAt = actor.UserID, by, &now
		row.UpdatedBy, row.UpdatedByKind, row.UpdatedAt = actor.UserID, by, now
		if err := s.writeEvent(ctx, row, in.ExpectedRevision); err != nil {
			return err
		}
		return s.readEvent(ctx, actor.OrgID, row.ID, &out)
	})
	return out, err
}

// DeleteEvent deletes an event with its contact links; its items stay,
// unlinked. A person's act.
func (s *service) DeleteEvent(ctx context.Context, actor Actor, id string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if !actor.Person() {
		return personOnly("delete an event")
	}
	if err := checkID("id", id); err != nil {
		return err
	}
	return s.notFound(ctx, s.store.DeleteEvent(ctx, actor.OrgID, id), "event", id)
}

// --- people met ---

// AddEventContacts links contacts to an event, or changes the links they
// have.
func (s *service) AddEventContacts(ctx context.Context, actor Actor, in AddEventContactsInput) ([]EventContact, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := checkID("event_id", in.EventID); err != nil {
		return nil, err
	}
	switch {
	case len(in.Contacts) == 0:
		return nil, invalid("contacts", "at least one")
	case len(in.Contacts) > MaxEventContacts:
		return nil, invalid("contacts", fmt.Sprintf("at most %d", MaxEventContacts))
	}
	ids := make([]string, 0, len(in.Contacts))
	for i, c := range in.Contacts {
		field := fmt.Sprintf("contacts[%d]", i)
		if c.ContactID == "" {
			return nil, invalid(field+".contact_id", "required")
		}
		if slices.Contains(ids, c.ContactID) {
			return nil, invalid(field+".contact_id", "named twice")
		}
		ids = append(ids, c.ContactID)
		if c.Role != "" && !slices.Contains(eventRoles, c.Role) {
			return nil, invalid(field+".role", "unknown role")
		}
		if c.NoteMD != nil {
			if err := checkLen(field+".note_md", *c.NoteMD, 0, maxEventContactNote); err != nil {
				return nil, err
			}
		}
	}
	var out []EventContact
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		out = nil
		if _, err := s.store.GetEvent(ctx, actor.OrgID, in.EventID); err != nil {
			return s.notFound(ctx, err, "event", in.EventID)
		}
		now := s.now()
		for _, c := range in.Contacts {
			if err := s.linkEventContact(ctx, actor, in.EventID, c, now); err != nil {
				return err
			}
		}
		all, err := s.eventContacts(ctx, actor.OrgID, EventContactFilter{OrgID: actor.OrgID, EventID: in.EventID, Limit: MaxEventContactsPerEvent})
		if err != nil {
			return err
		}
		for _, c := range all {
			if slices.Contains(ids, c.ContactID) {
				out = append(out, c)
			}
		}
		return nil
	})
	return out, err
}

func (s *service) linkEventContact(ctx context.Context, actor Actor, eventID string, c EventContactInput, now time.Time) error {
	if _, err := s.store.GetContact(ctx, actor.OrgID, c.ContactID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "contact_id", ID: c.ContactID}
		}
		return err
	}
	if c.FollowUpItemID != nil && *c.FollowUpItemID != "" {
		if err := s.checkFollowUpItem(ctx, actor.OrgID, eventID, c.ContactID, *c.FollowUpItemID); err != nil {
			return err
		}
	}
	cur, err := s.store.GetEventContact(ctx, actor.OrgID, eventID, c.ContactID)
	switch {
	case errors.Is(err, ErrNotFound):
		row := &store.GtmEventContact{
			OrgID: actor.OrgID, EventID: eventID, ContactID: c.ContactID, Role: string(EventRoleMet),
			CreatedBy: actor.UserID, CreatedByKind: string(actor.writtenBy()), UpdatedBy: actor.UserID,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		applyEventContact(row, c)
		return s.store.CreateEventContact(ctx, row)
	case err != nil:
		return err
	}
	expected := cur.Revision
	applyEventContact(cur, c)
	cur.UpdatedBy, cur.UpdatedAt = actor.UserID, now
	return s.store.UpdateEventContact(ctx, cur, expected)
}

func applyEventContact(row *store.GtmEventContact, c EventContactInput) {
	if c.Role != "" {
		row.Role = string(c.Role)
	}
	if c.NoteMD != nil {
		row.NoteMd = strings.TrimSpace(*c.NoteMD)
	}
	if c.FollowUpItemID != nil {
		row.FollowUpItemID = strPtrOrNil(*c.FollowUpItemID)
	}
}

// checkFollowUpItem is a follow-up item's rule: an email-type item of the
// org, for that contact and that event.
func (s *service) checkFollowUpItem(ctx context.Context, orgID, eventID, contactID, itemID string) error {
	it, err := s.store.GetItem(ctx, orgID, itemID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "follow_up_item_id", ID: itemID}
		}
		return err
	}
	switch {
	case !ItemFormat(it.Format).EmailType():
		return invalid("follow_up_item_id", "a follow-up is an email")
	case deref(it.ContactID) != contactID:
		return invalid("follow_up_item_id", "the item is not for this contact (its contact_id)")
	case deref(it.EventID) != eventID:
		return invalid("follow_up_item_id", "the item is not for this event (its event_id)")
	}
	return nil
}

// RemoveEventContact unlinks a contact from an event. A person's act.
func (s *service) RemoveEventContact(ctx context.Context, actor Actor, eventID, contactID string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if !actor.Person() {
		return personOnly("remove a contact from an event")
	}
	if err := firstErr(checkID("event_id", eventID), checkID("contact_id", contactID)); err != nil {
		return err
	}
	ok, err := s.store.DeleteEventContact(ctx, actor.OrgID, eventID, contactID)
	if err != nil {
		return err
	}
	if !ok {
		return s.notFound(ctx, ErrNotFound, "event contact", eventID+"/"+contactID)
	}
	return nil
}

// eventFollowedUp is the send's FOLLOWED_UP rule, in its transaction: an
// ATTENDED event one of whose MET contacts has row as its follow-up
// becomes FOLLOWED_UP once every MET contact's follow-up is SENT.
func (s *service) eventFollowedUp(ctx context.Context, actor Actor, row *store.GtmItem) error {
	// A follow-up is an item for its event (checkFollowUpItem): one for no
	// event follows no one up from one.
	if row.EventID == nil {
		return nil
	}
	links, err := s.allEventContacts(ctx, EventContactFilter{OrgID: row.OrgID, FollowUpItemID: row.ID, Limit: MaxEventContacts})
	if err != nil {
		return err
	}
	for _, l := range links {
		if EventRole(l.Role) != EventRoleMet {
			continue
		}
		ev, err := s.store.GetEvent(ctx, row.OrgID, l.EventID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return err
		}
		if EventStatus(ev.Status) != EventAttended {
			continue
		}
		done, err := s.everyMetFollowedUp(ctx, row.OrgID, ev.ID)
		if err != nil || !done {
			return err
		}
		now := s.now()
		by := string(actor.writtenBy())
		expected := ev.Revision
		ev.Status, ev.StatusReason = string(EventFollowedUp), "every contact met there was followed up"
		ev.StatusChangedBy, ev.StatusChangedByKind, ev.StatusChangedAt = actor.UserID, by, &now
		ev.UpdatedBy, ev.UpdatedByKind, ev.UpdatedAt = actor.UserID, by, now
		if err := s.store.UpdateEvent(ctx, ev, expected); err != nil {
			return err
		}
	}
	return nil
}

// EventRole is a stored role's name as an EventContactRole.
func EventRole(name string) EventContactRole { return EventContactRole(name) }

func (s *service) everyMetFollowedUp(ctx context.Context, orgID, eventID string) (bool, error) {
	links, err := s.allEventContacts(ctx, EventContactFilter{OrgID: orgID, EventID: eventID, Limit: MaxEventContactsPerEvent})
	if err != nil {
		return false, err
	}
	met := 0
	for _, l := range links {
		if EventRole(l.Role) != EventRoleMet {
			continue
		}
		met++
		if l.FollowUpItemID == nil {
			return false, nil
		}
		it, err := s.store.GetItem(ctx, orgID, *l.FollowUpItemID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			return false, err
		}
		if ItemStatus(it.Status) != ItemSent {
			return false, nil
		}
	}
	return met > 0, nil
}

// --- sources ---

// ListEventSources lists the org's event sources, oldest first, seeding the
// confs.tech topic files it lacks first.
func (s *service) ListEventSources(ctx context.Context, actor Actor) ([]EventSource, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if _, err := s.seedEventSources(ctx, actor.OrgID); err != nil {
		return nil, err
	}
	rows, err := s.store.ListEventSources(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	out := make([]EventSource, 0, len(rows))
	for _, r := range rows {
		out = append(out, eventSourceFromRow(r))
	}
	return out, nil
}

// seedEventSources inserts the confs.tech topic files of the org's topics,
// for this year and next, that it lacks (a URL it holds is left as it is,
// enabled or not), and returns the topics in force.
func (s *service) seedEventSources(ctx context.Context, orgID string) ([]string, error) {
	prefs, err := s.eventPreferences(ctx, orgID)
	if err != nil {
		return nil, err
	}
	topics := prefs.Topics
	if len(topics) == 0 {
		topics = DefaultEventTopics
	}
	now := s.now()
	var rows []*store.GtmEventSource
	for _, year := range []int{now.Year(), now.Year() + 1} {
		for _, t := range topics {
			rows = append(rows, &store.GtmEventSource{
				ID: ulid.Make().String(), OrgID: orgID, Kind: string(EventSourceConfsTech), URL: confsTechURL(t, year),
				Label: fmt.Sprintf("confs.tech %s %d", t, year), Enabled: ptr(true), Source: string(ChannelSourceSeed),
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			})
		}
	}
	return topics, s.store.SeedEventSources(ctx, rows)
}

// UpsertEventSource adds a source or changes one. A person's act: a URL
// the finder fetches is an egress decision.
func (s *service) UpsertEventSource(ctx context.Context, actor Actor, in UpsertEventSourceInput) (EventSource, error) {
	if err := s.admit(ctx, actor); err != nil {
		return EventSource{}, err
	}
	if !actor.Person() {
		return EventSource{}, personOnly("add or change an event source: propose the feed and a person adds it")
	}
	if !slices.Contains(feedKinds, in.Kind) {
		return EventSource{}, invalid("kind", "CONFS_TECH, ICAL or RSS")
	}
	if u, err := url.Parse(in.URL); err != nil || u.Scheme != "https" || u.Host == "" || len(in.URL) > MaxURLLen {
		return EventSource{}, invalid("url", "an https URL")
	}
	if err := checkLen("label", in.Label, 0, maxEventSourceLabel); err != nil {
		return EventSource{}, err
	}
	var out EventSource
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		now := s.now()
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 adds a source")
			}
			n, err := s.store.CountEventSources(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if n >= MaxEventSources {
				return invalid("url", fmt.Sprintf("an org reads at most %d event sources", MaxEventSources))
			}
			row := &store.GtmEventSource{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Kind: string(in.Kind), URL: in.URL, Label: strings.TrimSpace(in.Label),
				Enabled: ptr(in.Enabled), Source: string(ChannelSourcePerson), CreatedBy: actor.UserID, UpdatedBy: actor.UserID,
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			}
			if err := s.store.CreateEventSource(ctx, row); err != nil {
				return err
			}
			return s.readEventSource(ctx, actor.OrgID, row.ID, &out)
		}
		if err := checkRevision(in.ExpectedRevision); err != nil {
			return err
		}
		row, err := s.store.GetEventSource(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "event source", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if row.Source == string(ChannelSourceSeed) && (row.URL != in.URL || row.Kind != string(in.Kind)) {
			return invalid("url", "a seeded source's URL and kind are fixed: change the topics instead")
		}
		row.Kind, row.URL, row.Label, row.Enabled = string(in.Kind), in.URL, strings.TrimSpace(in.Label), ptr(in.Enabled)
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		if err := s.store.UpdateEventSource(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetEventSource(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		return s.readEventSource(ctx, actor.OrgID, row.ID, &out)
	})
	return out, err
}

func (s *service) readEventSource(ctx context.Context, orgID, id string, out *EventSource) error {
	stored, err := s.store.GetEventSource(ctx, orgID, id)
	if err != nil {
		return s.notFound(ctx, err, "event source", id)
	}
	*out = eventSourceFromRow(stored)
	return nil
}

// DeleteEventSource deletes a source a person added; its events stay. A
// person's act.
func (s *service) DeleteEventSource(ctx context.Context, actor Actor, id string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if !actor.Person() {
		return personOnly("delete an event source")
	}
	if err := checkID("id", id); err != nil {
		return err
	}
	return s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetEventSource(ctx, actor.OrgID, id)
		if err != nil {
			return s.notFound(ctx, err, "event source", id)
		}
		if row.Source == string(ChannelSourceSeed) {
			return ErrEventSourceSeeded
		}
		return s.store.DeleteEventSource(ctx, actor.OrgID, id)
	})
}

// GetEventFinderConfig is what the event finder reads first: the
// preferences, the topics in force, and the enabled sources to fetch (a
// confs.tech file of a past year, or of a topic no longer chosen, is left
// out).
func (s *service) GetEventFinderConfig(ctx context.Context, actor Actor) (EventFinderConfig, error) {
	if err := s.admit(ctx, actor); err != nil {
		return EventFinderConfig{}, err
	}
	topics, err := s.seedEventSources(ctx, actor.OrgID)
	if err != nil {
		return EventFinderConfig{}, err
	}
	prefs, err := s.eventPreferences(ctx, actor.OrgID)
	if err != nil {
		return EventFinderConfig{}, err
	}
	rows, err := s.store.ListEventSources(ctx, actor.OrgID)
	if err != nil {
		return EventFinderConfig{}, err
	}
	year := s.now().Year()
	cfg := EventFinderConfig{Preferences: prefs, Topics: topics}
	for _, r := range rows {
		src := eventSourceFromRow(r)
		if !src.Enabled {
			continue
		}
		if src.Seeded {
			y := confsTechYear(src.URL)
			if y < year || !slices.ContainsFunc(topics, func(t string) bool { return src.URL == confsTechURL(t, y) }) {
				continue
			}
		}
		cfg.Sources = append(cfg.Sources, src)
	}
	today := asDate(s.now())
	before := today.Add(CFPClosingWindow + 24*time.Hour)
	// Exhaust the start-date ordered pages before sorting by deadline: old
	// CFPs and later-starting events must not hide an imminent deadline.
	for offset := 0; ; offset += MaxEventPageSize {
		closing, err := s.store.ListEvents(ctx, EventFilter{OrgID: actor.OrgID, Statuses: []EventStatus{EventConsidering, EventRegistered}, CFPBefore: &before, Limit: MaxEventPageSize, Offset: offset})
		if err != nil {
			return EventFinderConfig{}, err
		}
		for _, r := range closing {
			if r.CfpDeadline != nil && !asDate(*r.CfpDeadline).Before(today) {
				cfg.CFPsClosing = append(cfg.CFPsClosing, eventFromRow(r))
			}
		}
		if len(closing) < MaxEventPageSize {
			break
		}
	}
	slices.SortStableFunc(cfg.CFPsClosing, func(a, b Event) int { return a.CFPDeadline.Compare(*b.CFPDeadline) })
	switch pos, err := s.store.GetPositioning(ctx, actor.OrgID); {
	case err == nil:
		cfg.Audiences = slices.Clone(pos.Audiences)
	case !errors.Is(err, ErrNotFound):
		return EventFinderConfig{}, err
	}
	return cfg, nil
}

// --- preferences ---

func (s *service) eventPreferences(ctx context.Context, orgID string) (EventPreferences, error) {
	row, err := s.store.GetOrgSettings(ctx, orgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return EventPreferences{}, nil
	case err != nil:
		return EventPreferences{}, err
	}
	return eventPreferencesFromRow(row), nil
}

// checkEventPreferences normalizes p (trimmed, de-duplicated lists) and
// checks it.
func checkEventPreferences(p *EventPreferences) error {
	clean := func(field string, vs []string, maxItems, maxLen int) ([]string, error) {
		out := []string{}
		for _, v := range vs {
			v = strings.Join(strings.Fields(v), " ")
			if v == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, v) }) {
				continue
			}
			if err := checkLen(field, v, 0, maxLen); err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		if len(out) > maxItems {
			return nil, invalid(field, fmt.Sprintf("at most %d", maxItems))
		}
		return out, nil
	}
	var err error
	p.HomeLabel = strings.TrimSpace(p.HomeLabel)
	if p.HomeCities, err = clean("home_cities", p.HomeCities, maxEventHomeCities, maxEventPlaceLen); err != nil {
		return err
	}
	if p.Flagships, err = clean("flagships", p.Flagships, maxEventFlagships, maxEventNameLen); err != nil {
		return err
	}
	if p.Topics, err = clean("topics", p.Topics, maxEventTopics, 40); err != nil {
		return err
	}
	for _, t := range p.Topics {
		if !topicPattern.MatchString(t) {
			return invalid("topics", fmt.Sprintf("%q is not a confs.tech topic (lower-case letters, digits and -)", t))
		}
	}
	p.HomeTimeZone = strings.TrimSpace(p.HomeTimeZone)
	if p.HomeTimeZone != "" {
		if _, err := time.LoadLocation(p.HomeTimeZone); err != nil || len(p.HomeTimeZone) > maxEventTimeZoneLen {
			return invalid("home_time_zone", "an IANA time zone, e.g. America/New_York")
		}
	}
	switch {
	case (p.HomeLatitude == nil) != (p.HomeLongitude == nil):
		return invalid("home_latitude", "latitude and longitude come together")
	case p.HomeLatitude != nil && (math.IsNaN(*p.HomeLatitude) || *p.HomeLatitude < -90 || *p.HomeLatitude > 90):
		return invalid("home_latitude", "-90 to 90")
	case p.HomeLongitude != nil && (math.IsNaN(*p.HomeLongitude) || *p.HomeLongitude < -180 || *p.HomeLongitude > 180):
		return invalid("home_longitude", "-180 to 180")
	case p.HomeRadiusKm < 0 || p.HomeRadiusKm > maxEventHomeRadiusKm:
		return invalid("home_radius_km", fmt.Sprintf("0 to %d", maxEventHomeRadiusKm))
	case p.HomeRadiusKm > 0 && p.HomeLatitude == nil:
		return invalid("home_radius_km", "a radius needs the home centre (latitude and longitude)")
	}
	return firstErr(checkLen("home_label", p.HomeLabel, 0, maxEventHomeLabel),
		checkLen("elsewhere_rule_md", p.ElsewhereRuleMD, 0, maxEventRuleLen))
}

// UpdateEventPreferences writes the org's event preferences at the
// settings revision read. A person's act.
func (s *service) UpdateEventPreferences(ctx context.Context, actor Actor, in UpdateEventPreferencesInput) (Settings, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Settings{}, err
	}
	if !actor.Person() {
		return Settings{}, personOnly("change the org's event preferences")
	}
	if in.ExpectedRevision < 0 {
		return Settings{}, invalid("expected_revision", "0 or more")
	}
	p := in.Preferences
	if err := checkEventPreferences(&p); err != nil {
		return Settings{}, err
	}
	var out Settings
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		now := s.now()
		row := &store.GtmOrgSetting{
			OrgID: actor.OrgID, EventHomeLabel: p.HomeLabel, EventHomeCities: p.HomeCities,
			EventHomeLat: p.HomeLatitude, EventHomeLon: p.HomeLongitude, EventHomeRadiusKm: p.HomeRadiusKm,
			EventHomeTimeZone: p.HomeTimeZone, EventElsewhereRuleMd: p.ElsewhereRuleMD,
			EventFlagships: p.Flagships, EventTopics: p.Topics,
			UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.store.PutEventPreferences(ctx, row, in.ExpectedRevision); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				cur, gerr := s.store.GetOrgSettings(ctx, actor.OrgID)
				current := int32(0)
				if gerr == nil {
					current = cur.Revision
				}
				return conflict(actor.OrgID, in.ExpectedRevision, current)
			}
			return err
		}
		stored, err := s.store.GetOrgSettings(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		out = settingsFromRow(stored)
		return nil
	})
	return out, err
}

// --- the finder's batch save ---

// SaveEvents saves a finder's (or a chat's) events as SUGGESTED, each
// independently. An event that is not HOME or FLAGSHIP is kept only when
// the model judged it high-value, with its reason (HIGH_VALUE). One stored
// already, by its source record or by name and first day, is updated in
// place while SUGGESTED; past that, a change of its days or URL upstream
// adds a note for a person and writes nothing else. A SKIPPED event is
// left as it is.
func (s *service) SaveEvents(ctx context.Context, actor Actor, in SaveEventsInput) (SaveEventsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return SaveEventsResult{}, err
	}
	switch {
	case len(in.Events) == 0:
		return SaveEventsResult{}, invalid("events", "at least one")
	case len(in.Events) > MaxSaveEvents:
		return SaveEventsResult{}, invalid("events", fmt.Sprintf("at most %d", MaxSaveEvents))
	}
	kind, label := EventSourceWeb, "the web"
	if in.SourceID != "" {
		src, err := s.store.GetEventSource(ctx, actor.OrgID, in.SourceID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return SaveEventsResult{}, &LinkError{Field: "source_id", ID: in.SourceID}
			}
			return SaveEventsResult{}, err
		}
		kind, label = EventSourceKind(src.Kind), src.Label
		if label == "" {
			label = src.URL
		}
	}
	out := SaveEventsResult{Results: make([]SaveEventResult, 0, len(in.Events))}
	for i, ev := range in.Events {
		res := SaveEventResult{Index: i}
		err := s.store.InTx(ctx, func(ctx context.Context) error {
			var err error
			res.EventID, res.Outcome, res.Note, err = s.saveEvent(ctx, actor, in.SourceID, kind, label, ev)
			return err
		})
		if err != nil {
			res.EventID, res.Outcome, res.Note = "", SaveEventFailed, saveEventError(err)
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

// saveEventError is a failed save's note: the refusal's own text, or a
// fixed one for an error that is not a refusal.
func saveEventError(err error) string {
	var v *ValidationError
	var l *LinkError
	var p *PersonOnlyError
	switch {
	case errors.As(err, &v), errors.As(err, &l), errors.As(err, &p), errors.Is(err, ErrEventExists):
		return err.Error()
	}
	return "could not be saved"
}

func (s *service) saveEvent(ctx context.Context, actor Actor, sourceID string, kind EventSourceKind, label string, in SaveEventInput) (string, SaveEventOutcome, string, error) {
	if err := firstErr(checkEventFields(&in.EventFields), checkLen("ref", in.Ref, 0, maxEventRefLen)); err != nil {
		return "", "", "", err
	}
	switch in.Placement {
	case EventPlacementHome, EventPlacementFlagship:
	default:
		if !in.HighValue || strings.TrimSpace(in.PlacementReason) == "" {
			return "", "", "", invalid("placement", "not in the home area and not a flagship: keep it only when it meets the org's rule for events elsewhere (high_value with its reason)")
		}
		in.Placement = EventPlacementHighValue
	}
	if in.CampaignID != "" {
		if err := s.checkCampaignLink(ctx, actor.OrgID, in.CampaignID); err != nil {
			return "", "", "", err
		}
	}
	now := s.now()
	var cur *store.GtmEvent
	var err error
	if in.Ref != "" {
		cur, err = s.store.FindEventBySourceRef(ctx, actor.OrgID, kind, in.Ref)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return "", "", "", err
		}
	}
	if cur == nil {
		byDay, err := s.store.FindEventByNameDay(ctx, actor.OrgID, in.Name, in.StartsOn)
		switch {
		case err == nil:
			if byDay.SourceKind != string(kind) || (in.Ref != "" && byDay.SourceRef != in.Ref) {
				return byDay.ID, SaveEventDuplicate, "also listed in " + label, nil
			}
			cur = byDay
		case !errors.Is(err, ErrNotFound):
			return "", "", "", err
		}
	}
	if cur == nil {
		row, err := newEventRow(actor, UpsertEventInput{EventFields: in.EventFields, Status: EventSuggested, SourceKind: kind, SourceRef: in.Ref}, now)
		if err != nil {
			return "", "", "", err
		}
		row.SourceID = strPtrOrNil(sourceID)
		if err := s.store.CreateEvent(ctx, row); err != nil {
			return "", "", "", err
		}
		return row.ID, SaveEventCreated, "", nil
	}
	expected := cur.Revision
	by := string(actor.writtenBy())
	switch EventStatus(cur.Status) {
	case EventSkipped:
		return cur.ID, SaveEventUnchanged, "skipped by a person", nil
	case EventSuggested:
		before := eventPersonFields(cur) + "\x00" + cur.FitReason + cur.SizeNote
		// The finder's own fields; a person's or an agent's notes, cost and
		// campaign stay.
		keep := *cur
		writeEventFields(cur, in.EventFields)
		cur.NotesMd, cur.CampaignID, cur.CostMinor, cur.Currency, cur.CostNote = keep.NotesMd, keep.CampaignID, keep.CostMinor, keep.Currency, keep.CostNote
		if in.SizeNote == "" {
			cur.SizeNote = keep.SizeNote
		}
		sameFit := cur.AudienceFit == nil && keep.AudienceFit == nil ||
			cur.AudienceFit != nil && keep.AudienceFit != nil && *cur.AudienceFit == *keep.AudienceFit
		if sameFit && eventPersonFields(cur)+"\x00"+cur.FitReason+cur.SizeNote == before {
			return cur.ID, SaveEventUnchanged, "", nil
		}
		cur.SourceID = strPtrOrNil(sourceID)
		cur.UpdatedBy, cur.UpdatedByKind, cur.UpdatedAt = actor.UserID, by, now
		if err := s.store.UpdateEvent(ctx, cur, expected); err != nil {
			return "", "", "", err
		}
		return cur.ID, SaveEventUpdated, "", nil
	}
	var changed []string
	if !sameDay(cur.StartsOn, in.StartsOn) || !sameDay(cur.EndsOn, *in.EndsOn) {
		changed = append(changed, fmt.Sprintf("days %s–%s → %s–%s", dateOf(cur.StartsOn), dateOf(cur.EndsOn), dateOf(in.StartsOn), dateOf(*in.EndsOn)))
	}
	if in.URL != "" && in.URL != cur.URL {
		changed = append(changed, "URL → "+in.URL)
	}
	if len(changed) == 0 {
		return cur.ID, SaveEventUnchanged, "", nil
	}
	note := fmt.Sprintf("Changed upstream (%s, per %s): %s.", dateOf(now), label, strings.Join(changed, "; "))
	if strings.Contains(cur.NotesMd, note[strings.Index(note, ":")+2:]) {
		return cur.ID, SaveEventUnchanged, "", nil
	}
	notes := strings.TrimSpace(cur.NotesMd + "\n\n" + note)
	if len([]rune(notes)) > maxEventNotesLen {
		return cur.ID, SaveEventUnchanged, "notes full; upstream change not noted", nil
	}
	cur.NotesMd = notes
	cur.UpdatedBy, cur.UpdatedByKind, cur.UpdatedAt = actor.UserID, by, now
	if err := s.store.UpdateEvent(ctx, cur, expected); err != nil {
		return "", "", "", err
	}
	return cur.ID, SaveEventNoted, note, nil
}

// --- conversions ---

func eventFromRow(r *store.GtmEvent) Event {
	return Event{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, StartsOn: asDate(r.StartsOn), EndsOn: asDate(r.EndsOn),
		StartsAt: r.StartsAt, EndsAt: r.EndsAt, Online: r.Online, City: r.City, Country: r.Country, Venue: r.Venue,
		Latitude: r.Latitude, Longitude: r.Longitude, URL: r.URL, CostMinor: r.CostMinor, Currency: r.Currency, CostNote: r.CostNote,
		Placement: EventPlacement(r.Placement), PlacementReason: r.PlacementReason, AudienceFit: r.AudienceFit,
		FitReason: r.FitReason, SizeNote: r.SizeNote, CFPURL: r.CfpURL, CFPDeadline: datePtr(r.CfpDeadline),
		Status: EventStatus(r.Status), StatusReason: r.StatusReason, StatusChangedBy: r.StatusChangedBy,
		StatusChangedByKind: WrittenBy(r.StatusChangedByKind), StatusChangedAt: r.StatusChangedAt,
		CampaignID: deref(r.CampaignID), NotesMD: r.NotesMd, SourceKind: EventSourceKind(r.SourceKind), SourceRef: r.SourceRef,
		SourceID: deref(r.SourceID), CreatedBy: r.CreatedBy, CreatedByKind: WrittenBy(r.CreatedByKind),
		UpdatedBy: r.UpdatedBy, UpdatedByKind: WrittenBy(r.UpdatedByKind), Revision: r.Revision,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func eventContactFromRow(r *store.GtmEventContact, c *store.GtmContact) EventContact {
	out := EventContact{
		EventID: r.EventID, ContactID: r.ContactID, Role: EventContactRole(r.Role), NoteMD: r.NoteMd,
		FollowUpItemID: deref(r.FollowUpItemID), CreatedBy: r.CreatedBy, CreatedByKind: WrittenBy(r.CreatedByKind),
		UpdatedBy: r.UpdatedBy, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if c != nil {
		out.ContactName, out.ContactEmail = c.Name, c.Email
	}
	return out
}

func eventSourceFromRow(r *store.GtmEventSource) EventSource {
	return EventSource{
		ID: r.ID, Kind: EventSourceKind(r.Kind), URL: r.URL, Label: r.Label, Enabled: r.Enabled == nil || *r.Enabled,
		LastReadAt: r.LastReadAt, LastCount: r.LastCount, LastError: r.LastError,
		Seeded: r.Source == string(ChannelSourceSeed), CreatedBy: r.CreatedBy, Revision: r.Revision,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func eventPreferencesFromRow(r *store.GtmOrgSetting) EventPreferences {
	return EventPreferences{
		HomeLabel: r.EventHomeLabel, HomeCities: nonNil(slices.Clone(r.EventHomeCities)),
		HomeLatitude: r.EventHomeLat, HomeLongitude: r.EventHomeLon, HomeRadiusKm: r.EventHomeRadiusKm,
		HomeTimeZone: r.EventHomeTimeZone, ElsewhereRuleMD: r.EventElsewhereRuleMd,
		Flagships: nonNil(slices.Clone(r.EventFlagships)), Topics: nonNil(slices.Clone(r.EventTopics)),
	}
}
