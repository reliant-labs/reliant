// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// EventStatus is where an event stands for the org (gtm_events.status).
// SUGGESTED is the event finder's; every other status is a person's marker:
// GTM never registers anyone, pays or submits a form.
type EventStatus string

// EventStatus values.
const (
	EventSuggested   EventStatus = "GTM_EVENT_STATUS_SUGGESTED"
	EventConsidering EventStatus = "GTM_EVENT_STATUS_CONSIDERING"
	EventRegistered  EventStatus = "GTM_EVENT_STATUS_REGISTERED"
	EventAttended    EventStatus = "GTM_EVENT_STATUS_ATTENDED"
	EventFollowedUp  EventStatus = "GTM_EVENT_STATUS_FOLLOWED_UP"
	EventSkipped     EventStatus = "GTM_EVENT_STATUS_SKIPPED"
)

// EventPlacement is where an event sits against the org's location rule
// (gtm_events.placement): in its home area, on its flagship list, judged
// high-value elsewhere (with a reason), online, or not placed.
type EventPlacement string

// EventPlacement values.
const (
	EventPlacementHome      EventPlacement = "GTM_EVENT_PLACEMENT_HOME"
	EventPlacementFlagship  EventPlacement = "GTM_EVENT_PLACEMENT_FLAGSHIP"
	EventPlacementHighValue EventPlacement = "GTM_EVENT_PLACEMENT_HIGH_VALUE"
	EventPlacementOnline    EventPlacement = "GTM_EVENT_PLACEMENT_ONLINE"
	EventPlacementUnknown   EventPlacement = "GTM_EVENT_PLACEMENT_UNKNOWN"
)

// EventSourceKind is where an event came from (gtm_events.source_kind) and
// how a finder source is parsed (gtm_event_sources.kind): PERSON for one a
// person or a chat added, WEB for one an agent read off a page; a source
// row is CONFS_TECH, ICAL or RSS only.
type EventSourceKind string

// EventSourceKind values.
const (
	EventSourcePerson    EventSourceKind = "GTM_EVENT_SOURCE_KIND_PERSON"
	EventSourceConfsTech EventSourceKind = "GTM_EVENT_SOURCE_KIND_CONFS_TECH"
	EventSourceICal      EventSourceKind = "GTM_EVENT_SOURCE_KIND_ICAL"
	EventSourceRSS       EventSourceKind = "GTM_EVENT_SOURCE_KIND_RSS"
	EventSourceWeb       EventSourceKind = "GTM_EVENT_SOURCE_KIND_WEB"
)

// EventContactRole is how a contact is linked to an event
// (gtm_event_contacts.role).
type EventContactRole string

// EventContactRole values.
const (
	EventRoleMet       EventContactRole = "GTM_EVENT_CONTACT_ROLE_MET"
	EventRoleSpeaker   EventContactRole = "GTM_EVENT_CONTACT_ROLE_SPEAKER"
	EventRoleOrganizer EventContactRole = "GTM_EVENT_CONTACT_ROLE_ORGANIZER"
	EventRoleSponsor   EventContactRole = "GTM_EVENT_CONTACT_ROLE_SPONSOR"
)

// EventFilter selects events for Store.ListEvents, by first day then name.
type EventFilter struct {
	OrgID string
	// Statuses, when set, keeps events in one of them.
	Statuses []EventStatus
	// From and To, when set, keep the events whose days overlap [From, To):
	// ends_on on or after From's day, starts_on before To's day (the
	// calendar's read).
	From *time.Time
	To   *time.Time
	// CampaignID is a nil link (any), a pointer to "" (unlinked) or an id.
	CampaignID *string
	// Placement, when set, keeps events placed so.
	Placement EventPlacement
	// CFPBefore, when set, keeps events whose CFP deadline is before its day.
	CFPBefore *time.Time
	Limit     int
	Offset    int
}

// EventContactFilter selects event contacts for Store.ListEventContacts:
// each field that is not "" must match. Rows come by event, then when they
// were linked.
type EventContactFilter struct {
	OrgID          string
	EventID        string
	ContactID      string
	FollowUpItemID string
	Limit          int
	Offset         int
}

// EventSourceRead is what Store.RecordEventSourceRead writes on a source:
// the finder's read of it.
type EventSourceRead struct {
	At time.Time
	// Count is how many events the read parsed.
	Count int32
	// Error is why the read failed; "" when it worked.
	Error string
}
