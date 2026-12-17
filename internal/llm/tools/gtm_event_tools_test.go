// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

func gtmToolDay(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestGTMEventTools(t *testing.T) {
	kcd := gtm.Event{
		ID: "ev-1", Name: "KCD Florida", StartsOn: gtmToolDay("2027-02-19"), EndsOn: gtmToolDay("2027-02-19"), City: "Miami",
		Placement: gtm.EventPlacementHome, Status: gtm.EventSuggested, SourceKind: gtm.EventSourceConfsTech, Revision: 2,
	}

	t.Run("list and read one whole, in short names", func(t *testing.T) {
		m := gtmMock(t)
		m.ListEventsFunc = func(_ context.Context, a gtm.Actor, in gtm.ListEventsInput) (gtm.ListEventsResult, error) {
			assert.Equal(t, gtmAgent, a)
			assert.Equal(t, []gtm.EventStatus{gtm.EventRegistered}, in.Statuses)
			require.NotNil(t, in.From)
			assert.Equal(t, gtmToolDay("2027-02-01"), *in.From)
			return gtm.ListEventsResult{Events: []gtm.Event{kcd}}, nil
		}
		m.GetEventFunc = func(_ context.Context, _ gtm.Actor, id string) (gtm.EventDetail, error) {
			assert.Equal(t, "ev-1", id)
			return gtm.EventDetail{Event: kcd, Contacts: []gtm.EventContact{{EventID: "ev-1", ContactID: "c-1", ContactName: "Ana", Role: gtm.EventRoleMet, NoteMD: "platform"}}}, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmEvents, m, nil), gtmTestChat, `{"statuses":["REGISTERED"],"from":"2027-02-01"}`))
		ev := out["events"].([]any)[0].(map[string]any)
		assert.Equal(t, "2027-02-19", ev["starts_on"])
		assert.Equal(t, "HOME", ev["placement"])
		assert.Equal(t, "SUGGESTED", ev["status"])
		assert.Equal(t, "CONFS_TECH", ev["source"])
		one := decodeGTM(t, runGTM(t, newGTMTestTool(ToolListGtmEvents, m, nil), gtmTestChat, `{"id":"ev-1"}`))
		c := one["contacts"].([]any)[0].(map[string]any)
		assert.Equal(t, "MET", c["role"])
		assert.Equal(t, "platform", c["note_md"])
	})

	t.Run("save_gtm_event creates, edits over the stored fields, and skips with a reason", func(t *testing.T) {
		m := gtmMock(t)
		m.UpsertEventFunc = func(_ context.Context, _ gtm.Actor, in gtm.UpsertEventInput) (gtm.UpsertEventResult, error) {
			e := kcd
			e.Name, e.NotesMD = in.Name, in.NotesMD
			return gtm.UpsertEventResult{Event: e, Created: in.ID == ""}, nil
		}
		resp := runGTM(t, newGTMTestTool(ToolSaveGtmEvent, m, nil), gtmTestChat, `{"name":"KCD Florida"}`)
		assert.True(t, resp.IsError, "a new event needs starts_on")
		decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvent, m, nil), gtmTestChat, `{"name":"KCD Florida","starts_on":"2027-02-19","placement":"HOME"}`))
		in := m.Calls("UpsertEvent")[0].Args[2].(gtm.UpsertEventInput)
		assert.Equal(t, gtm.EventPlacementHome, in.Placement)
		assert.Equal(t, gtmToolDay("2027-02-19"), in.StartsOn)

		m.GetEventFunc = func(context.Context, gtm.Actor, string) (gtm.EventDetail, error) {
			return gtm.EventDetail{Event: kcd}, nil
		}
		decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvent, m, nil), gtmTestChat, `{"id":"ev-1","expected_revision":2,"notes_md":"CFP per the CNCF page, fetched 2026-12-09."}`))
		in = m.Calls("UpsertEvent")[1].Args[2].(gtm.UpsertEventInput)
		assert.Equal(t, "KCD Florida", in.Name, "an edit keeps what it does not name")
		assert.Equal(t, "Miami", in.City)
		assert.Equal(t, int32(2), in.ExpectedRevision)

		m.SetEventStatusFunc = func(_ context.Context, _ gtm.Actor, in gtm.SetEventStatusInput) (gtm.Event, error) {
			assert.Equal(t, gtm.EventSkipped, in.Status)
			assert.Equal(t, "Online only.", in.Reason)
			e := kcd
			e.Status = gtm.EventSkipped
			return e, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvent, m, nil), gtmTestChat, `{"id":"ev-1","expected_revision":2,"skip_reason":"Online only."}`))
		assert.Equal(t, "SKIPPED", out["status"])
	})

	t.Run("editing a multi-day event preserves an omitted end date", func(t *testing.T) {
		m := gtmMock(t)
		multi := kcd
		multi.EndsOn = gtmToolDay("2027-02-21")
		m.GetEventFunc = func(context.Context, gtm.Actor, string) (gtm.EventDetail, error) {
			return gtm.EventDetail{Event: multi}, nil
		}
		m.UpsertEventFunc = func(_ context.Context, _ gtm.Actor, in gtm.UpsertEventInput) (gtm.UpsertEventResult, error) {
			assert.Equal(t, multi.StartsOn, in.StartsOn)
			require.NotNil(t, in.EndsOn)
			assert.Equal(t, multi.EndsOn, *in.EndsOn)
			assert.Equal(t, "Updated note", in.NotesMD)
			return gtm.UpsertEventResult{Event: multi}, nil
		}
		decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvent, m, nil), gtmTestChat,
			`{"id":"ev-1","expected_revision":2,"starts_on":"2027-02-19","notes_md":"Updated note"}`))
	})

	t.Run("link_gtm_event_contact records the person met and the follow-up", func(t *testing.T) {
		m := gtmMock(t)
		m.AddEventContactsFunc = func(_ context.Context, _ gtm.Actor, in gtm.AddEventContactsInput) ([]gtm.EventContact, error) {
			require.Len(t, in.Contacts, 1)
			c := in.Contacts[0]
			assert.Equal(t, gtm.EventRoleMet, c.Role)
			assert.Nil(t, c.NoteMD, "an omitted note is kept")
			require.NotNil(t, c.FollowUpItemID)
			return []gtm.EventContact{{EventID: in.EventID, ContactID: c.ContactID, Role: gtm.EventRoleMet, FollowUpItemID: *c.FollowUpItemID}}, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolLinkGtmEventContact, m, nil), gtmTestChat, `{"event_id":"ev-1","contact_id":"c-1","role":"MET","follow_up_item_id":"it-9"}`))
		assert.Equal(t, "it-9", out["follow_up_item_id"])
	})

	t.Run("the finder's config says when preferences are missing", func(t *testing.T) {
		m := gtmMock(t)
		m.GetEventFinderConfigFunc = func(context.Context, gtm.Actor) (gtm.EventFinderConfig, error) {
			return gtm.EventFinderConfig{Topics: gtm.DefaultEventTopics, Sources: []gtm.EventSource{{ID: "s-1", Kind: gtm.EventSourceICal, URL: "https://example.com/a.ics"}}}, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolGetGtmEventFinderConfig, m, nil), gtmTestChat, `{}`))
		assert.Equal(t, false, out["ready"])
		assert.Contains(t, out["note"], "GTM › Settings")
		assert.Equal(t, "ICAL", out["sources"].([]any)[0].(map[string]any)["kind"])
	})

	t.Run("save_gtm_events reports each outcome", func(t *testing.T) {
		m := gtmMock(t)
		m.SaveEventsFunc = func(_ context.Context, _ gtm.Actor, in gtm.SaveEventsInput) (gtm.SaveEventsResult, error) {
			assert.Equal(t, "s-1", in.SourceID)
			require.Len(t, in.Events, 2)
			assert.True(t, in.Events[1].HighValue)
			assert.Equal(t, gtm.EventPlacementUnknown, in.Events[1].Placement)
			return gtm.SaveEventsResult{Results: []gtm.SaveEventResult{
				{Index: 0, EventID: "ev-1", Outcome: gtm.SaveEventCreated},
				{Index: 1, Outcome: gtm.SaveEventFailed, Note: "placement: not in the home area"},
			}}, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvents, m, nil), gtmTestChat,
			`{"source_id":"s-1","events":[{"ref":"u1","name":"A","starts_on":"2027-01-14","placement":"HOME"},{"ref":"u2","name":"B","starts_on":"2027-06-29","placement":"UNKNOWN","high_value":true,"placement_reason":"On the rule."}]}`))
		assert.Equal(t, float64(1), out["created"])
		assert.Equal(t, float64(1), out["failed"])
		resp := runGTM(t, newGTMTestTool(ToolSaveGtmEvents, m, nil), gtmTestChat, `{"events":[{"name":"A","starts_on":"14 Jan"}]}`)
		assert.True(t, resp.IsError)
	})
}

// The finder's save step applies the judge's decisions: only kept events
// (and stored ones that changed upstream) are saved, an empty judgement
// list after a judge ran saves no new one, and max_new keeps the best fit.
func TestGTMEventTools_SaveWithJudgements(t *testing.T) {
	var saved []gtm.SaveEventsInput
	m := gtmMock(t)
	m.SaveEventsFunc = func(_ context.Context, _ gtm.Actor, in gtm.SaveEventsInput) (gtm.SaveEventsResult, error) {
		saved = append(saved, in)
		out := gtm.SaveEventsResult{}
		for i := range in.Events {
			out.Results = append(out.Results, gtm.SaveEventResult{Index: i, EventID: fmt.Sprintf("ev-%d", i), Outcome: gtm.SaveEventCreated})
		}
		return out, nil
	}
	events := `[{"key":"s1#0","source_id":"s1","name":"Home meetup","starts_on":"2027-01-14","placement":"HOME"},` +
		`{"key":"s1#1","source_id":"s1","name":"Far conf","starts_on":"2027-03-01","placement":"UNKNOWN"},` +
		`{"key":"s2#0","source_id":"s2","name":"Big conf","starts_on":"2027-06-29","placement":"UNKNOWN"},` +
		`{"key":"s2#1","source_id":"s2","name":"Moved","starts_on":"2027-02-01","placement":"HOME","already_stored":true}]`
	judgements := `[{"key":"s1#0","keep":true,"audience_fit":0.6},{"key":"s1#1","keep":false},{"key":"s2#0","keep":true,"high_value":true,"placement_reason":"On the rule.","audience_fit":0.9}]`
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvents, m, nil), gtmTestChat,
		`{"events":`+events+`,"judged":true,"judgements":`+judgements+`,"max_new":1}`))
	assert.Equal(t, float64(2), out["not_kept"], "the one not kept, and the lower fit past max_new")
	require.Len(t, saved, 1, "s1 kept nothing within max_new")
	assert.Equal(t, "s2", saved[0].SourceID)
	require.Len(t, saved[0].Events, 2)
	assert.Equal(t, "Big conf", saved[0].Events[0].Name)
	assert.True(t, saved[0].Events[0].HighValue)
	assert.Equal(t, "Moved", saved[0].Events[1].Name, "a stored event that changed is saved whatever the judge said")
	results := out["results"].([]any)
	assert.Equal(t, "HIGH_VALUE", results[0].(map[string]any)["placement"])
	assert.Equal(t, float64(2), results[0].(map[string]any)["index"])

	saved = nil
	out = decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvents, m, nil), gtmTestChat, `{"events":`+events+`,"judged":true,"judgements":[]}`))
	assert.Equal(t, float64(3), out["not_kept"])
	require.Len(t, saved, 1)
	assert.Len(t, saved[0].Events, 1, "only the stored event")
}

func TestGTMEventTools_ParseFeed(t *testing.T) {
	m := gtmMock(t)
	m.ParseEventFeedFunc = func(_ context.Context, _ gtm.Actor, in gtm.ParseEventFeedInput) (gtm.ParseEventFeedResult, error) {
		assert.Equal(t, "s1", in.SourceID)
		assert.Equal(t, "BEGIN:VCALENDAR", in.Text)
		end := gtmToolDay("2027-02-20")
		return gtm.ParseEventFeedResult{SourceID: "s1", Kind: gtm.EventSourceICal, Parsed: 3, Stored: 1, Candidates: []gtm.EventCandidate{{
			Key: "s1#0", Ref: "uid-1", Description: "Talks.", AlreadyStored: true, HighValue: true,
			EventFields: gtm.EventFields{Name: "KCD Florida", StartsOn: gtmToolDay("2027-02-19"), EndsOn: &end, City: "Miami", Placement: gtm.EventPlacementUnknown, PlacementReason: "Stored decision."},
		}}}, nil
	}
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolParseGtmEventFeed, m, nil), gtmTestChat, `{"source_id":"s1","text":"BEGIN:VCALENDAR"}`))
	assert.Equal(t, "ICAL", out["kind"])
	c := out["candidates"].([]any)[0].(map[string]any)
	assert.Equal(t, "s1#0", c["key"])
	assert.Equal(t, "s1", c["source_id"])
	assert.Equal(t, "2027-02-20", c["ends_on"])
	assert.Equal(t, "UNKNOWN", c["placement"])
	assert.Equal(t, true, c["already_stored"])
	assert.Equal(t, true, c["high_value"])
	assert.Equal(t, "Stored decision.", c["placement_reason"])
	assert.Equal(t, "Talks.", c["description"])
}

// The event calendar runs list_gtm_events and save_gtm_event as nodes: their
// structured results are what its next nodes read, and the text an agent
// reads is unchanged. A digest reads each saved event's add-to-calendar link.
func TestGTMEventTools_NodeExposure(t *testing.T) {
	for tool, fields := range map[string][]string{
		ToolListGtmEvents: {"event", "contacts", "item_ids", "events", "next_page_token"},
		ToolSaveGtmEvent:  {"id", "notes_md", "revision", "status"},
		ToolSaveGtmEvents: {"results"},
	} {
		require.True(t, IsNodeExposedTool(tool), tool)
		schema := NodeOutputSchema(tool)
		require.NotNil(t, schema, tool)
		for _, f := range fields {
			_, ok := schema.Properties.Get(f)
			assert.True(t, ok, "%s.%s", tool, f)
		}
	}
	assert.False(t, IsNodeExposedTool(ToolLinkGtmEventContact))

	kcd := gtm.Event{ID: "ev-1", Name: "KCD Florida", StartsOn: gtmToolDay("2027-02-19"), EndsOn: gtmToolDay("2027-02-19"),
		Placement: gtm.EventPlacementHome, Status: gtm.EventRegistered, SourceKind: gtm.EventSourceConfsTech, Revision: 2, NotesMD: "Booth 4."}
	m := gtmMock(t)
	m.ListEventsFunc = func(context.Context, gtm.Actor, gtm.ListEventsInput) (gtm.ListEventsResult, error) {
		return gtm.ListEventsResult{Events: []gtm.Event{kcd}}, nil
	}
	m.GetEventFunc = func(context.Context, gtm.Actor, string) (gtm.EventDetail, error) {
		return gtm.EventDetail{Event: kcd}, nil
	}
	list := runGTM(t, newGTMTestTool(ToolListGtmEvents, m, nil), gtmTestChat, `{"statuses":["REGISTERED"]}`)
	var data ListGtmEventsOutput
	require.NoError(t, json.Unmarshal([]byte(list.Metadata), &data))
	require.Len(t, data.Events, 1)
	assert.Equal(t, "REGISTERED", data.Events[0].Status)
	assert.Nil(t, data.Event)
	text := decodeGTM(t, list)
	assert.Contains(t, text, "events", "the text an agent reads is as it was")
	one := runGTM(t, newGTMTestTool(ToolListGtmEvents, m, nil), gtmTestChat, `{"id":"ev-1"}`)
	data = ListGtmEventsOutput{}
	require.NoError(t, json.Unmarshal([]byte(one.Metadata), &data))
	require.NotNil(t, data.Event)
	assert.Equal(t, "Booth 4.", data.Event.NotesMD, "whole, notes and all")
	assert.Equal(t, int32(2), data.Event.Revision)

	m.SaveEventsFunc = func(_ context.Context, _ gtm.Actor, in gtm.SaveEventsInput) (gtm.SaveEventsResult, error) {
		return gtm.SaveEventsResult{Results: []gtm.SaveEventResult{{Index: 0, EventID: "ev-2", Outcome: gtm.SaveEventCreated}}}, nil
	}
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolSaveGtmEvents, m, nil), gtmTestChat,
		`{"source_id":"s-1","events":[{"ref":"u1","name":"Miami JS","starts_on":"2027-01-14","city":"Miami","placement":"HOME"}]}`))
	link := out["results"].([]any)[0].(map[string]any)["calendar_url"].(string)
	assert.True(t, strings.HasPrefix(link, "https://calendar.google.com/calendar/render?action=TEMPLATE"), link)
	assert.Contains(t, link, "dates=20270114%2F20270115")
}
