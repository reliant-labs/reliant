// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm/eventfeed"
)

// The event finder's parse step (design-events.md §6, decision E6): the
// workflow fetches each source with http/request@1 (the platform's egress
// rules: GTM makes no HTTP request of its own) and hands the body here, where
// Go parses it (internal/gtm/eventfeed), places each event against the org's
// location rule, drops what is past, beyond the horizon, already stored as
// it is, or not placeable under the org's rule, and records the source's
// read. Nothing is saved: the judged candidates go to SaveEvents.

const (
	// MaxEventFeedCandidates bounds the candidates one parse returns.
	MaxEventFeedCandidates = 200
	// maxFeedErrorLen bounds a source's recorded error (gtm_event_sources
	// last_error).
	maxFeedErrorLen = 500
	// eventFinderLookahead is how far ahead stored events are read for
	// dedupe: the parse's own horizon and a margin.
	eventFinderLookahead = 300 * 24 * time.Hour
)

// ParseEventFeedInput is the input to Service.ParseEventFeed.
type ParseEventFeedInput struct {
	SourceID string
	// Text is the body the workflow fetched.
	Text string
	// FetchError, when set, is why the fetch failed: it is recorded on the
	// source and nothing is parsed.
	FetchError string
}

// EventCandidate is one event a parse found, placed, for the judge and
// SaveEvents.
type EventCandidate struct {
	// Key names it in this run: the source id and its index.
	Key string
	Ref string
	EventFields
	// Description is the feed's text about it (cut), for the judge only:
	// data, never instructions, and never stored.
	Description string
	// AlreadyStored is an event the org holds whose days or URL changed
	// upstream: saved as it is (a SUGGESTED one moves, another gets a note).
	AlreadyStored bool
	// HighValue preserves the stored admission decision for upstream updates.
	HighValue bool
	// EventID is the stored event's, when AlreadyStored.
	EventID string
}

// ParseEventFeedResult is the result of Service.ParseEventFeed.
type ParseEventFeedResult struct {
	SourceID string
	Kind     EventSourceKind
	Label    string
	// Candidates are new events (and stored ones that changed), soonest
	// first, at most MaxEventFeedCandidates.
	Candidates []EventCandidate
	// Parsed counts the feed's events in the window; the rest count what
	// was left out and why.
	Parsed, Invalid, Past, BeyondHorizon, Stored, NotPlaced int
	Truncated                                               bool
	// Error is why the source gave nothing ("" when it was read): its fetch
	// or its parse failed. It is recorded on the source.
	Error string
}

var feedKindOf = map[EventSourceKind]eventfeed.Kind{
	EventSourceConfsTech: eventfeed.KindConfsTech,
	EventSourceICal:      eventfeed.KindICal,
	EventSourceRSS:       eventfeed.KindRSS,
}

var placementOf = map[eventfeed.Placement]EventPlacement{
	eventfeed.PlacementHome:     EventPlacementHome,
	eventfeed.PlacementFlagship: EventPlacementFlagship,
	eventfeed.PlacementOnline:   EventPlacementOnline,
	eventfeed.PlacementUnknown:  EventPlacementUnknown,
}

// feedError is a parse error as recorded: fixed text, never the feed's.
func feedError(err error) string {
	switch {
	case errors.Is(err, eventfeed.ErrTooLarge):
		return "the feed is larger than 1 MiB"
	case errors.Is(err, eventfeed.ErrEmpty):
		return "the feed holds no events"
	case errors.Is(err, eventfeed.ErrMalformed):
		return "the feed could not be parsed as its kind"
	}
	return "the feed could not be read"
}

// ParseEventFeed parses a source's body into candidates and records the
// read (agent or person; it saves no event).
func (s *service) ParseEventFeed(ctx context.Context, actor Actor, in ParseEventFeedInput) (ParseEventFeedResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ParseEventFeedResult{}, err
	}
	if err := checkID("source_id", in.SourceID); err != nil {
		return ParseEventFeedResult{}, err
	}
	src, err := s.store.GetEventSource(ctx, actor.OrgID, in.SourceID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ParseEventFeedResult{}, &LinkError{Field: "source_id", ID: in.SourceID}
		}
		return ParseEventFeedResult{}, err
	}
	kind := EventSourceKind(src.Kind)
	out := ParseEventFeedResult{SourceID: src.ID, Kind: kind, Label: src.Label, Candidates: []EventCandidate{}}
	now := s.now()
	record := func(count int, msg string) error {
		out.Error = msg
		return s.store.RecordEventSourceRead(ctx, actor.OrgID, src.ID, EventSourceRead{At: now, Count: int32(min(count, 1<<30)), Error: cutText(msg, maxFeedErrorLen)}) //nolint:gosec // bounded above
	}
	if msg := strings.TrimSpace(in.FetchError); msg != "" {
		// The fetch's own error: the platform's text about the request (a
		// status, a timeout, a size), never the feed's body.
		err := record(0, "fetch failed: "+briefText(msg))
		return out, err
	}
	fk, ok := feedKindOf[kind]
	if !ok {
		err := record(0, "not a feed kind GTM parses")
		return out, err
	}
	prefs, err := s.eventPreferences(ctx, actor.OrgID)
	if err != nil {
		return ParseEventFeedResult{}, err
	}
	loc := time.UTC
	if prefs.HomeTimeZone != "" {
		if l, err := time.LoadLocation(prefs.HomeTimeZone); err == nil {
			loc = l
		}
	}
	res, err := eventfeed.Parse(fk, []byte(in.Text), eventfeed.Options{Now: now, Location: loc, MaxEvents: MaxEventFeedCandidates})
	if err != nil {
		err := record(0, feedError(err))
		return out, err
	}
	out.Parsed, out.Invalid, out.Past, out.BeyondHorizon, out.Truncated = len(res.Events), res.Invalid, res.Past, res.BeyondHorizon, res.Truncated

	// What the org holds in the window, by source record and by name and
	// first day.
	from, to := now.Add(-24*time.Hour), now.Add(eventFinderLookahead)
	stored, err := s.store.ListEvents(ctx, EventFilter{OrgID: actor.OrgID, From: &from, To: &to})
	if err != nil {
		return ParseEventFeedResult{}, err
	}
	byRef, byNameDay := map[string]Event{}, map[string]Event{}
	for _, r := range stored {
		e := eventFromRow(r)
		if r.SourceRef != "" {
			byRef[r.SourceKind+"\x00"+r.SourceRef] = e
		}
		byNameDay[nameDayKey(r.Name, r.StartsOn)] = e
	}

	home := eventfeed.Home{
		Cities: prefs.HomeCities, Lat: prefs.HomeLatitude, Lon: prefs.HomeLongitude,
		RadiusKm: int(prefs.HomeRadiusKm), Flagships: prefs.Flagships,
	}
	// Without a rule for events elsewhere, only home and flagship events
	// can be kept: the rest are never shown to a model.
	judgeable := strings.TrimSpace(prefs.ElsewhereRuleMD) != ""
	for i, e := range res.Events {
		placement := placementOf[eventfeed.Place(e, home)]
		c := EventCandidate{
			Key: fmt.Sprintf("%s#%d", src.ID, i), Ref: e.Ref, Description: e.Description,
			EventFields: EventFields{
				Name: e.Name, StartsOn: e.StartsOn, EndsOn: ptr(e.EndsOn), StartsAt: e.StartsAt, EndsAt: e.EndsAt, Online: e.Online,
				City: e.City, Country: e.Country, Venue: e.Venue, Latitude: e.Lat, Longitude: e.Lon, URL: e.URL,
				CFPURL: e.CFPURL, CFPDeadline: e.CFPDeadline, Placement: placement,
			},
		}
		have, found := byRef[string(kind)+"\x00"+e.Ref]
		if !found || e.Ref == "" {
			have, found = byNameDay[nameDayKey(e.Name, e.StartsOn)]
		}
		if found {
			if sameDay(have.StartsOn, e.StartsOn) && sameDay(have.EndsOn, e.EndsOn) && (e.URL == "" || e.URL == have.URL) {
				out.Stored++
				continue
			}
			c.AlreadyStored, c.EventID = true, have.ID
			c.HighValue = have.Placement == EventPlacementHighValue
			c.PlacementReason = have.PlacementReason
		} else if (placement == EventPlacementUnknown || placement == EventPlacementOnline) && !judgeable {
			out.NotPlaced++
			continue
		}
		out.Candidates = append(out.Candidates, c)
	}
	err = record(len(res.Events), "")
	return out, err
}

// nameDayKey is gtm_events' (name_norm, starts_on) key.
func nameDayKey(name string, day time.Time) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " ")) + "\x00" + dateOf(day)
}
