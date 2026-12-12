// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// Events: the inputs and outputs of the events methods (events.go). The
// enums and store filters are in domain_events.go.

const (
	// DefaultEventPageSize and MaxEventPageSize bound ListEvents.
	DefaultEventPageSize = 100
	MaxEventPageSize     = 200
	// MaxEventItems bounds the item ids GetEvent returns.
	MaxEventItems = 100
	// MaxEventContacts bounds the contacts GetEvent returns, and
	// AddEventContacts takes at once.
	MaxEventContacts = 50
	// MaxEventContactsPerEvent bounds the contacts GetEvent returns.
	MaxEventContactsPerEvent = 500
	// MaxSaveEvents bounds a SaveEvents batch (save_gtm_events).
	MaxSaveEvents = 50
	// MaxEventSources bounds an org's event sources.
	MaxEventSources = 100

	maxEventNameLen      = 300
	maxEventPlaceLen     = 200
	maxEventCountryLen   = 100
	maxEventVenueLen     = 300
	maxEventNoteLen      = 300
	maxEventReasonLen    = 1000
	maxEventNotesLen     = 20000
	maxEventRefLen       = 300
	maxEventContactNote  = 4000
	maxEventSourceLabel  = 200
	maxEventHomeLabel    = 200
	maxEventHomeCities   = 50
	maxEventFlagships    = 100
	maxEventTopics       = 30
	maxEventRuleLen      = 4000
	maxEventHomeRadiusKm = 1000
	maxEventTimeZoneLen  = 64
)

// DefaultEventTopics are the confs.tech topics the finder reads when the
// org names none (design-events.md §6).
var DefaultEventTopics = []string{"general", "devops", "javascript", "data", "security", "opensource"}

// Event is an event (gtm_events) as clients see it.
type Event struct {
	ID    string
	OrgID string
	Name  string
	// StartsOn and EndsOn are the event's own days (dates at 00:00 UTC).
	StartsOn time.Time
	EndsOn   time.Time
	// StartsAt and EndsAt are the instants, when a feed gave them.
	StartsAt  *time.Time
	EndsAt    *time.Time
	Online    bool
	City      string
	Country   string
	Venue     string
	Latitude  *float64
	Longitude *float64
	URL       string
	// CostMinor is the cost in minor units of Currency, when known.
	CostMinor       *int64
	Currency        string
	CostNote        string
	Placement       EventPlacement
	PlacementReason string
	AudienceFit     *float64
	FitReason       string
	SizeNote        string
	CFPURL          string
	CFPDeadline     *time.Time
	Status          EventStatus
	StatusReason    string
	// StatusChangedBy is who last set the status ("" until it first
	// moves), StatusChangedByKind whether a person or an agent did.
	StatusChangedBy     string
	StatusChangedByKind WrittenBy
	StatusChangedAt     *time.Time
	CampaignID          string
	NotesMD             string
	SourceKind          EventSourceKind
	SourceRef           string
	SourceID            string
	CreatedBy           string
	CreatedByKind       WrittenBy
	UpdatedBy           string
	UpdatedByKind       WrittenBy
	Revision            int32
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// EventContact is a contact linked to an event (gtm_event_contacts).
type EventContact struct {
	EventID        string
	ContactID      string
	Role           EventContactRole
	NoteMD         string
	FollowUpItemID string
	CreatedBy      string
	CreatedByKind  WrittenBy
	UpdatedBy      string
	Revision       int32
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// ContactName and ContactEmail are the contact's, for display.
	ContactName  string
	ContactEmail string
}

// EventSource is a feed the event finder reads (gtm_event_sources).
type EventSource struct {
	ID         string
	Kind       EventSourceKind
	URL        string
	Label      string
	Enabled    bool
	LastReadAt *time.Time
	LastCount  int32
	LastError  string
	// Seeded is a confs.tech topic file seeded from the preferences'
	// topics; a person added it otherwise.
	Seeded    bool
	CreatedBy string
	Revision  int32
	CreatedAt time.Time
	UpdatedAt time.Time
}

// EventPreferences are the org's event preferences (on gtm_org_settings).
type EventPreferences struct {
	HomeLabel  string
	HomeCities []string
	// HomeLatitude and HomeLongitude are both set or both nil.
	HomeLatitude  *float64
	HomeLongitude *float64
	HomeRadiusKm  int32
	// HomeTimeZone is an IANA zone; "" is UTC.
	HomeTimeZone    string
	ElsewhereRuleMD string
	Flagships       []string
	// Topics are the confs.tech topics; empty is DefaultEventTopics.
	Topics []string
}

// EventFields are an event's writable fields (UpsertEventInput).
type EventFields struct {
	Name string
	// StartsOn is required; EndsOn nil is StartsOn. Dates (any time of day
	// is dropped).
	StartsOn        time.Time
	EndsOn          *time.Time
	StartsAt        *time.Time
	EndsAt          *time.Time
	Online          bool
	City            string
	Country         string
	Venue           string
	Latitude        *float64
	Longitude       *float64
	URL             string
	CostMinor       *int64
	Currency        string
	CostNote        string
	Placement       EventPlacement
	PlacementReason string
	AudienceFit     *float64
	FitReason       string
	SizeNote        string
	CFPURL          string
	CFPDeadline     *time.Time
	CampaignID      string
	NotesMD         string
}

// ListEventsInput is the input to Service.ListEvents.
type ListEventsInput struct {
	Statuses []EventStatus
	// From and To keep the events whose days overlap [From, To).
	From *time.Time
	To   *time.Time
	// CampaignID is nil (any), a pointer to "" (none) or a campaign.
	CampaignID *string
	Placement  EventPlacement
	// CFPBefore keeps the events whose CFP closes before its day.
	CFPBefore *time.Time
	PageSize  int
	PageToken string
}

// ListEventsResult is the result of Service.ListEvents.
type ListEventsResult struct {
	Events        []Event
	NextPageToken string
}

// EventDetail is an event with its contacts and items (GetEvent).
type EventDetail struct {
	Event    Event
	Contacts []EventContact
	// ItemIDs are the items drafted for it, at most MaxEventItems.
	ItemIDs []string
}

// UpsertEventInput is the input to Service.UpsertEvent.
type UpsertEventInput struct {
	// ID "" creates an event (ExpectedRevision 0).
	ID               string
	ExpectedRevision int32
	EventFields
	// Status is a new event's ("": CONSIDERING for a person, SUGGESTED for
	// an agent, which creates SUGGESTED only). An update never writes it.
	Status EventStatus
	// SourceKind ("": PERSON) and SourceRef are a new event's.
	SourceKind EventSourceKind
	SourceRef  string
}

// UpsertEventResult is the result of Service.UpsertEvent.
type UpsertEventResult struct {
	Event   Event
	Created bool
}

// SetEventStatusInput is the input to Service.SetEventStatus.
type SetEventStatusInput struct {
	ID               string
	ExpectedRevision int32
	Status           EventStatus
	Reason           string
}

// EventContactInput is one contact AddEventContacts links. On a contact
// already linked, a zero Role and a nil NoteMD or FollowUpItemID keep what
// is stored.
type EventContactInput struct {
	ContactID string
	// Role "" is MET on a new link.
	Role   EventContactRole
	NoteMD *string
	// FollowUpItemID, when set, records the item that followed the
	// contact up: an email-type item of the org for this contact and this
	// event. "" clears it.
	FollowUpItemID *string
}

// AddEventContactsInput is the input to Service.AddEventContacts.
type AddEventContactsInput struct {
	EventID  string
	Contacts []EventContactInput
}

// UpsertEventSourceInput is the input to Service.UpsertEventSource.
type UpsertEventSourceInput struct {
	// ID "" adds a source (ExpectedRevision 0).
	ID               string
	ExpectedRevision int32
	Kind             EventSourceKind
	URL              string
	Label            string
	Enabled          bool
}

// UpdateEventPreferencesInput is the input to
// Service.UpdateEventPreferences.
type UpdateEventPreferencesInput struct {
	// ExpectedRevision is the settings revision read (0: none saved).
	ExpectedRevision int32
	Preferences      EventPreferences
}

// EventFinderConfig is what the event finder reads first
// (get_gtm_event_finder_config): the preferences, the topics in force, and
// the enabled sources to fetch.
type EventFinderConfig struct {
	Preferences EventPreferences
	Topics      []string
	Sources     []EventSource
	// CFPsClosing are the CONSIDERING and REGISTERED events whose call for
	// papers closes within CFPClosingWindow, soonest first.
	CFPsClosing []Event
	// Audiences are the positioning's audiences, for the judge's fit.
	Audiences []string
}

// CFPClosingWindow is how soon a CFP deadline is "closing" for the finder's
// digest.
const CFPClosingWindow = 14 * 24 * time.Hour

// SaveEventInput is one event a finder (or a chat) saves as SUGGESTED.
type SaveEventInput struct {
	// Ref is the record's id in its source (an iCal UID, a confs.tech URL);
	// "" for none.
	Ref string
	EventFields
	// HighValue is the model's judgement, for an event that is not HOME or
	// FLAGSHIP, that it meets the org's elsewhere rule; PlacementReason
	// says why. Without it such an event is refused.
	HighValue bool
}

// SaveEventsInput is the input to Service.SaveEvents.
type SaveEventsInput struct {
	// SourceID is the finder source the events came from; "" for an
	// agent's own read of the web (WEB).
	SourceID string
	Events   []SaveEventInput
}

// SaveEventOutcome is what SaveEvents did with one event.
type SaveEventOutcome string

// SaveEventOutcome values.
const (
	SaveEventCreated SaveEventOutcome = "created"
	// SaveEventUpdated is a SUGGESTED event updated in place.
	SaveEventUpdated SaveEventOutcome = "updated"
	// SaveEventNoted is an event past SUGGESTED whose upstream days or URL
	// changed: a note was added for a person, nothing else was written.
	SaveEventNoted SaveEventOutcome = "noted"
	// SaveEventUnchanged is an event stored as given (or SKIPPED).
	SaveEventUnchanged SaveEventOutcome = "unchanged"
	// SaveEventDuplicate is an event another source listed first (same
	// name, same first day): it is a sign of prominence.
	SaveEventDuplicate SaveEventOutcome = "duplicate"
	SaveEventFailed    SaveEventOutcome = "failed"
)

// SaveEventResult is one event's outcome in a SaveEvents batch.
type SaveEventResult struct {
	Index   int
	EventID string
	Outcome SaveEventOutcome
	// Note says more: the other source of a duplicate, or why it failed.
	Note string
}

// SaveEventsResult is the result of Service.SaveEvents.
type SaveEventsResult struct {
	Results []SaveEventResult
}
