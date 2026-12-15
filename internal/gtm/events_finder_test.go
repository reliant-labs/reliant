// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The finder's parse step over a recorded iCal feed: candidates placed by
// the org's home area, what the org already holds left out, the read (or
// its error) recorded on the source, and nothing saved.
func TestParseStoredHighValueChanges(t *testing.T) {
	for _, status := range []EventStatus{EventSuggested, EventRegistered} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			src, err := f.svc.UpsertEventSource(ctx(), person, UpsertEventSourceInput{Kind: EventSourceICal, URL: "https://example.com/events.ics", Enabled: true})
			require.NoError(t, err)
			fields := EventFields{Name: "Remote builders", StartsOn: day("2027-01-14"), Placement: EventPlacementUnknown, PlacementReason: "Builders match the rule."}
			saved, err := f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{{Ref: "remote", HighValue: true, EventFields: fields}}})
			require.NoError(t, err)
			require.Equal(t, SaveEventCreated, saved.Results[0].Outcome)
			id := saved.Results[0].EventID
			if status == EventRegistered {
				ev, err := f.svc.GetEvent(ctx(), person, id)
				require.NoError(t, err)
				_, err = f.svc.SetEventStatus(ctx(), person, SetEventStatusInput{ID: id, ExpectedRevision: ev.Event.Revision, Status: status})
				require.NoError(t, err)
			}
			// No elsewhere rule remains: a stored decision must still survive.
			body := "BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VEVENT\nUID:remote\nSUMMARY:Remote builders\nDTSTART;VALUE=DATE:20270115\nURL:https://example.com/changed\nEND:VEVENT\nEND:VCALENDAR"
			parsed, err := f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: src.ID, Text: body})
			require.NoError(t, err)
			require.Len(t, parsed.Candidates, 1)
			c := parsed.Candidates[0]
			assert.True(t, c.AlreadyStored)
			assert.True(t, c.HighValue)
			assert.Equal(t, fields.PlacementReason, c.PlacementReason)
			updated, err := f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{{Ref: c.Ref, HighValue: c.HighValue, EventFields: c.EventFields}}})
			require.NoError(t, err)
			want := SaveEventUpdated
			if status == EventRegistered {
				want = SaveEventNoted
			}
			assert.Equal(t, want, updated.Results[0].Outcome, updated.Results[0].Note)
		})
	}
}

func TestParseEventFeed(t *testing.T) {
	f := newFixture(t)
	body, err := os.ReadFile("eventfeed/testdata/miami.ics")
	require.NoError(t, err)
	_, err = f.svc.UpdateEventPreferences(ctx(), person, UpdateEventPreferencesInput{Preferences: EventPreferences{
		HomeLabel: "Miami, FL", HomeCities: []string{"Miami", "Doral"}, HomeTimeZone: "America/New_York",
	}})
	require.NoError(t, err)
	src, err := f.svc.UpsertEventSource(ctx(), person, UpsertEventSourceInput{Kind: EventSourceICal, URL: "https://example.com/miami.ics", Label: "Miami", Enabled: true})
	require.NoError(t, err)

	res, err := f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: src.ID, Text: string(body)})
	require.NoError(t, err)
	assert.Empty(t, res.Error)
	require.NotEmpty(t, res.Candidates)
	for _, c := range res.Candidates {
		assert.Contains(t, []EventPlacement{EventPlacementHome, EventPlacementFlagship}, c.Placement, c.Name)
		assert.False(t, c.AlreadyStored)
	}
	assert.Positive(t, res.NotPlaced, "with no rule for events elsewhere, an online event is not placeable")
	var injection *EventCandidate
	for i := range res.Candidates {
		if res.Candidates[i].Ref == "evt-ccc333@events.example" {
			injection = &res.Candidates[i]
		}
	}
	require.NotNil(t, injection, "an injection-looking name is data: it passes through, placed by its place")
	assert.Equal(t, EventPlacementHome, injection.Placement)
	list, err := f.svc.ListEvents(ctx(), person, ListEventsInput{})
	require.NoError(t, err)
	assert.Empty(t, list.Events, "a parse saves nothing")
	stored, err := f.svc.ListEventSources(ctx(), person)
	require.NoError(t, err)
	for _, s := range stored {
		if s.ID == src.ID {
			require.NotNil(t, s.LastReadAt)
			assert.Equal(t, int32(res.Parsed), s.LastCount)
			assert.Empty(t, s.LastError)
		}
	}

	// Saved once, it is left out of the next parse.
	first := res.Candidates[0]
	saved, err := f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{{Ref: first.Ref, EventFields: first.EventFields}}})
	require.NoError(t, err)
	require.Equal(t, SaveEventCreated, saved.Results[0].Outcome, saved.Results[0].Note)
	again, err := f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: src.ID, Text: string(body)})
	require.NoError(t, err)
	assert.Equal(t, 1, again.Stored)
	assert.Len(t, again.Candidates, len(res.Candidates)-1)

	// A fetch that failed, or a body that is not a feed, is the source's
	// error; the run goes on.
	failed, err := f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: src.ID, FetchError: "HTTP status 404"})
	require.NoError(t, err)
	assert.Equal(t, "fetch failed: HTTP status 404", failed.Error)
	bad, err := f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: src.ID, Text: "<html>not a calendar</html>"})
	require.NoError(t, err)
	assert.NotEmpty(t, bad.Error)
	assert.Empty(t, bad.Candidates)
	stored, err = f.svc.ListEventSources(ctx(), person)
	require.NoError(t, err)
	for _, s := range stored {
		if s.ID == src.ID {
			assert.Equal(t, bad.Error, s.LastError)
			assert.Zero(t, s.LastCount)
		}
	}

	_, err = f.svc.ParseEventFeed(ctx(), agent, ParseEventFeedInput{SourceID: "nope", Text: string(body)})
	var link *LinkError
	require.ErrorAs(t, err, &link)
}
