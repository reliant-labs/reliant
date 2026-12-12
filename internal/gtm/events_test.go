// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"fmt"
	"testing"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kcdFields() EventFields {
	return EventFields{Name: "KCD Florida", StartsOn: day("2027-02-19"), City: "Miami", Country: "USA", Placement: EventPlacementHome}
}

func (f *fixture) event(t *testing.T, a Actor, fields EventFields) Event {
	t.Helper()
	res, err := f.svc.UpsertEvent(ctx(), a, UpsertEventInput{EventFields: fields})
	require.NoError(t, err)
	require.True(t, res.Created)
	return res.Event
}

func TestEventStatusRules(t *testing.T) {
	t.Run("an agent's event is SUGGESTED; a person's CONSIDERING", func(t *testing.T) {
		f := newFixture(t)
		ev := f.event(t, agent, kcdFields())
		assert.Equal(t, EventSuggested, ev.Status)
		assert.Equal(t, WrittenByAgent, ev.CreatedByKind)
		assert.Equal(t, day("2027-02-19"), ev.EndsOn, "ends_on defaults to starts_on")
		mine := kcdFields()
		mine.Name = "eMerge Americas"
		assert.Equal(t, EventConsidering, f.event(t, person, mine).Status)
		_, err := f.svc.UpsertEvent(ctx(), agent, UpsertEventInput{EventFields: mine, Status: EventRegistered})
		requirePersonOnly(t, err)
	})
	t.Run("an agent only skips a suggestion, with a reason", func(t *testing.T) {
		f := newFixture(t)
		ev := f.event(t, agent, kcdFields())
		_, err := f.svc.SetEventStatus(ctx(), agent, SetEventStatusInput{ID: ev.ID, ExpectedRevision: ev.Revision, Status: EventRegistered})
		requirePersonOnly(t, err)
		_, err = f.svc.SetEventStatus(ctx(), agent, SetEventStatusInput{ID: ev.ID, ExpectedRevision: ev.Revision, Status: EventSkipped})
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		skipped, err := f.svc.SetEventStatus(ctx(), agent, SetEventStatusInput{ID: ev.ID, ExpectedRevision: ev.Revision, Status: EventSkipped, Reason: "Online only."})
		require.NoError(t, err)
		assert.Equal(t, EventSkipped, skipped.Status)
		assert.Equal(t, "Online only.", skipped.StatusReason)
		assert.Equal(t, WrittenByAgent, skipped.StatusChangedByKind)
		// Back from SKIPPED is a person's.
		_, err = f.svc.SetEventStatus(ctx(), agent, SetEventStatusInput{ID: ev.ID, ExpectedRevision: skipped.Revision, Status: EventSuggested})
		requirePersonOnly(t, err)
		back, err := f.svc.SetEventStatus(ctx(), person, SetEventStatusInput{ID: ev.ID, ExpectedRevision: skipped.Revision, Status: EventRegistered})
		require.NoError(t, err)
		assert.Equal(t, EventRegistered, back.Status)
		assert.Equal(t, WrittenByPerson, back.StatusChangedByKind)
		_, err = f.svc.SetEventStatus(ctx(), person, SetEventStatusInput{ID: ev.ID, ExpectedRevision: skipped.Revision, Status: EventAttended})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
	})
	t.Run("past SUGGESTED an agent edits notes, fit and cost note only", func(t *testing.T) {
		f := newFixture(t)
		ev := f.event(t, person, kcdFields())
		in := UpsertEventInput{ID: ev.ID, ExpectedRevision: ev.Revision, EventFields: kcdFields()}
		in.NotesMD, in.FitReason, in.CostNote = "Platform people.", "Kubernetes crowd.", "Free for speakers"
		in.AudienceFit = ptr(0.8)
		res, err := f.svc.UpsertEvent(ctx(), agent, in)
		require.NoError(t, err)
		assert.Equal(t, "Platform people.", res.Event.NotesMD)
		assert.Equal(t, EventConsidering, res.Event.Status, "an upsert never moves the status")
		in.ExpectedRevision = res.Event.Revision
		in.StartsOn = day("2027-02-20")
		_, err = f.svc.UpsertEvent(ctx(), agent, in)
		requirePersonOnly(t, err)
		_, err = f.svc.UpsertEvent(ctx(), person, in)
		require.NoError(t, err)
	})
	t.Run("an agent deletes nothing and removes no contact", func(t *testing.T) {
		f := newFixture(t)
		ev := f.event(t, agent, kcdFields())
		requirePersonOnly(t, f.svc.DeleteEvent(ctx(), agent, ev.ID))
		requirePersonOnly(t, f.svc.RemoveEventContact(ctx(), agent, ev.ID, "c"))
		require.NoError(t, f.svc.DeleteEvent(ctx(), person, ev.ID))
		_, err := f.svc.GetEvent(ctx(), person, ev.ID)
		require.ErrorIs(t, err, ErrNotFound)
	})
	t.Run("a high-value event needs its reason, and a cost its currency", func(t *testing.T) {
		f := newFixture(t)
		fields := kcdFields()
		fields.Placement = EventPlacementHighValue
		_, err := f.svc.UpsertEvent(ctx(), person, UpsertEventInput{EventFields: fields})
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "placement_reason", v.Field)
		fields = kcdFields()
		fields.CostMinor = ptr(int64(29900))
		_, err = f.svc.UpsertEvent(ctx(), person, UpsertEventInput{EventFields: fields})
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "currency", v.Field)
	})
	t.Run("another org's events are not found", func(t *testing.T) {
		f := newFixture(t)
		ev := f.event(t, person, kcdFields())
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.GetEvent(ctx(), other, ev.ID)
		require.ErrorIs(t, err, ErrNotFound)
		list, err := f.svc.ListEvents(ctx(), other, ListEventsInput{})
		require.NoError(t, err)
		assert.Empty(t, list.Events)
	})
}

func requirePersonOnly(t *testing.T, err error) {
	t.Helper()
	var p *PersonOnlyError
	require.ErrorAs(t, err, &p)
}

func TestEventContactsAndFollowedUp(t *testing.T) {
	f := newFixture(t)
	ev := f.event(t, person, kcdFields())
	ana, err := f.svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Ana Ruiz", Email: "ana@acme.example"})
	require.NoError(t, err)
	bo, err := f.svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Bo Lee", Email: "bo@acme.example"})
	require.NoError(t, err)
	note := "Runs their platform team; asked about GPU scheduling."
	links, err := f.svc.AddEventContacts(ctx(), agent, AddEventContactsInput{EventID: ev.ID, Contacts: []EventContactInput{
		{ContactID: ana.Contact.ID, NoteMD: &note},
		{ContactID: bo.Contact.ID, Role: EventRoleSpeaker},
	}})
	require.NoError(t, err)
	require.Len(t, links, 2)
	assert.Equal(t, EventRoleMet, links[0].Role)
	assert.Equal(t, "Ana Ruiz", links[0].ContactName)

	_, err = f.svc.AddEventContacts(ctx(), agent, AddEventContactsInput{EventID: ev.ID, Contacts: []EventContactInput{{ContactID: "nope"}}})
	var link *LinkError
	require.ErrorAs(t, err, &link)

	// The follow-up is an email for the contact and the event.
	post, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatShortPost, Title: "Recap", EventID: ev.ID})
	require.NoError(t, err)
	assert.Equal(t, ev.ID, post.EventID)
	_, err = f.svc.AddEventContacts(ctx(), agent, AddEventContactsInput{EventID: ev.ID, Contacts: []EventContactInput{{ContactID: ana.Contact.ID, FollowUpItemID: &post.ID}}})
	var v *ValidationError
	require.ErrorAs(t, err, &v)

	mail, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
		Format: FormatEmail, Title: "Good to meet you", BodyMD: "Hi Ana", EmailSubject: "KCD Florida",
		ContactID: ana.Contact.ID, EventID: ev.ID, Status: ItemReview,
	})
	require.NoError(t, err)
	links, err = f.svc.AddEventContacts(ctx(), agent, AddEventContactsInput{EventID: ev.ID, Contacts: []EventContactInput{{ContactID: ana.Contact.ID, FollowUpItemID: &mail.ID}}})
	require.NoError(t, err)
	require.Len(t, links, 1)
	assert.Equal(t, mail.ID, links[0].FollowUpItemID)
	assert.Equal(t, note, links[0].NoteMD, "a nil note keeps the stored one")

	brief, err := f.svc.GetDraftingBrief(ctx(), agent, GetDraftingBriefInput{ItemID: mail.ID})
	require.NoError(t, err)
	require.NotNil(t, brief.Event)
	assert.Equal(t, "KCD Florida", brief.Event.Name)
	assert.Equal(t, note, brief.Event.ContactNoteMD)

	detail, err := f.svc.GetEvent(ctx(), person, ev.ID)
	require.NoError(t, err)
	assert.Len(t, detail.Contacts, 2)
	assert.ElementsMatch(t, []string{post.ID, mail.ID}, detail.ItemIDs)

	// Sending the one MET contact's follow-up of an ATTENDED event marks it
	// FOLLOWED_UP; the speaker is not someone met.
	cur, err := f.svc.GetEvent(ctx(), person, ev.ID)
	require.NoError(t, err)
	attended, err := f.svc.SetEventStatus(ctx(), person, SetEventStatusInput{ID: ev.ID, ExpectedRevision: cur.Event.Revision, Status: EventAttended})
	require.NoError(t, err)
	approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: mail.ID, ExpectedRevision: mail.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), person, f.send(approved))
	require.NoError(t, err)
	done, err := f.svc.GetEvent(ctx(), person, ev.ID)
	require.NoError(t, err)
	assert.Equal(t, EventFollowedUp, done.Event.Status)
	assert.Greater(t, done.Event.Revision, attended.Revision)
}

func TestEventContactsBeyondFirstPage(t *testing.T) {
	f := newFixture(t)
	ev := f.event(t, person, kcdFields())
	mail := f.itemAt(t, FormatEmail, ItemDraft)
	row, err := f.store.GetItem(ctx(), person.OrgID, mail.ID)
	require.NoError(t, err)
	row.Status = string(ItemSent)
	require.NoError(t, f.store.UpdateItem(ctx(), row, row.Revision))
	for i := 0; i <= MaxEventContactsPerEvent; i++ {
		id := fmt.Sprintf("contact-%04d", i)
		link := &store.GtmEventContact{OrgID: person.OrgID, EventID: ev.ID, ContactID: id,
			Role: string(EventRoleMet), FollowUpItemID: &mail.ID, CreatedAt: t0}
		if i == MaxEventContactsPerEvent {
			link.FollowUpItemID = nil
		}
		f.store.ev().contacts[eventContactKey(person.OrgID, ev.ID, id)] = link
	}
	s := f.svc.(*service)
	done, err := s.everyMetFollowedUp(ctx(), person.OrgID, ev.ID)
	require.NoError(t, err)
	assert.False(t, done, "an unfinished MET contact beyond the first page prevents completion")
	detail, err := f.svc.GetEvent(ctx(), person, ev.ID)
	require.NoError(t, err)
	assert.Len(t, detail.Contacts, MaxEventContactsPerEvent+1)
	last := f.store.ev().contacts[eventContactKey(person.OrgID, ev.ID, fmt.Sprintf("contact-%04d", MaxEventContactsPerEvent))]
	last.FollowUpItemID = &mail.ID
	done, err = s.everyMetFollowedUp(ctx(), person.OrgID, ev.ID)
	require.NoError(t, err)
	assert.True(t, done)
}

func TestEventLinkIsNotContent(t *testing.T) {
	f := newFixture(t)
	ev := f.event(t, person, kcdFields())
	it := f.itemAt(t, FormatLongPost, ItemApproved)
	got, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, EventID: &ev.ID})
	require.NoError(t, err)
	assert.Equal(t, ItemApproved, got.Status, "linking an event never sends an item back to review")
	assert.Equal(t, ev.ID, got.EventID)
	list, err := f.svc.ListItems(ctx(), person, ListItemsInput{EventID: &ev.ID})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	missing := "nope"
	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: got.Revision, EventID: &missing})
	var link *LinkError
	require.ErrorAs(t, err, &link)
	assert.Equal(t, "event_id", link.Field)
}

func TestEventSourcesAndPreferences(t *testing.T) {
	f := newFixture(t)
	srcs, err := f.svc.ListEventSources(ctx(), person)
	require.NoError(t, err)
	require.Len(t, srcs, 2*len(DefaultEventTopics), "this year's and next year's default topics")
	assert.True(t, srcs[0].Seeded)
	assert.Equal(t, confsTechURL("general", t0.Year()), srcs[0].URL)

	_, err = f.svc.UpsertEventSource(ctx(), agent, UpsertEventSourceInput{Kind: EventSourceICal, URL: "https://example.com/a.ics"})
	requirePersonOnly(t, err)
	_, err = f.svc.UpsertEventSource(ctx(), person, UpsertEventSourceInput{Kind: EventSourceICal, URL: "http://example.com/a.ics"})
	var v *ValidationError
	require.ErrorAs(t, err, &v)
	mine, err := f.svc.UpsertEventSource(ctx(), person, UpsertEventSourceInput{Kind: EventSourceICal, URL: "https://example.com/a.ics", Label: "Miami", Enabled: true})
	require.NoError(t, err)
	assert.False(t, mine.Seeded)
	require.ErrorIs(t, f.svc.DeleteEventSource(ctx(), person, srcs[0].ID), ErrEventSourceSeeded)

	// Preferences: a person's; topics pick the seeded files.
	_, err = f.svc.UpdateEventPreferences(ctx(), agent, UpdateEventPreferencesInput{})
	requirePersonOnly(t, err)
	_, err = f.svc.UpdateEventPreferences(ctx(), person, UpdateEventPreferencesInput{Preferences: EventPreferences{HomeRadiusKm: 40}})
	require.ErrorAs(t, err, &v)
	assert.Equal(t, "home_radius_km", v.Field)
	_, err = f.svc.UpdateEventPreferences(ctx(), person, UpdateEventPreferencesInput{Preferences: EventPreferences{HomeTimeZone: "Mars/Olympus"}})
	require.ErrorAs(t, err, &v)
	set, err := f.svc.UpdateEventPreferences(ctx(), person, UpdateEventPreferencesInput{Preferences: EventPreferences{
		HomeLabel: "Miami, FL", HomeCities: []string{" Miami ", "miami", "Miami Beach"}, HomeLatitude: ptr(25.76), HomeLongitude: ptr(-80.19),
		HomeRadiusKm: 40, HomeTimeZone: "America/New_York", Flagships: []string{"KubeCon North America"}, Topics: []string{"devops"},
	}})
	require.NoError(t, err)
	assert.Equal(t, int32(1), set.Revision)
	assert.Equal(t, []string{"Miami", "Miami Beach"}, set.EventPreferences.HomeCities)
	got, err := f.svc.GetGtmSettings(ctx(), person)
	require.NoError(t, err)
	assert.Equal(t, "Miami, FL", got.EventPreferences.HomeLabel)
	_, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{ExpectedRevision: 1, CRMIncludeBodies: true})
	require.NoError(t, err)
	got, err = f.svc.GetGtmSettings(ctx(), person)
	require.NoError(t, err)
	assert.Equal(t, "Miami, FL", got.EventPreferences.HomeLabel, "the settings write keeps the event preferences")

	cfg, err := f.svc.GetEventFinderConfig(ctx(), agent)
	require.NoError(t, err)
	assert.Equal(t, []string{"devops"}, cfg.Topics)
	var urls []string
	for _, s := range cfg.Sources {
		urls = append(urls, s.URL)
	}
	assert.ElementsMatch(t, []string{confsTechURL("devops", t0.Year()), confsTechURL("devops", t0.Year()+1), "https://example.com/a.ics"}, urls,
		"only the topics in force, and enabled sources")
}

func TestEventFinderCFPsAcrossPages(t *testing.T) {
	f := newFixture(t)
	today := asDate(t0)
	for i := range MaxEventPageSize + 2 {
		fields := kcdFields()
		fields.Name = fmt.Sprintf("CFP %d", i)
		fields.StartsOn = today.AddDate(0, 0, i+30)
		deadline := today.AddDate(0, 0, -1)
		switch i {
		case MaxEventPageSize:
			deadline = today.AddDate(0, 0, 5)
		case MaxEventPageSize + 1:
			deadline = today
		}
		fields.CFPDeadline = &deadline
		f.event(t, person, fields)
	}
	cfg, err := f.svc.GetEventFinderConfig(ctx(), agent)
	require.NoError(t, err)
	require.Len(t, cfg.CFPsClosing, 2)
	assert.Equal(t, today, *cfg.CFPsClosing[0].CFPDeadline)
	assert.Equal(t, today.AddDate(0, 0, 5), *cfg.CFPsClosing[1].CFPDeadline)
}

func TestSaveEvents(t *testing.T) {
	f := newFixture(t)
	src, err := f.svc.UpsertEventSource(ctx(), person, UpsertEventSourceInput{Kind: EventSourceICal, URL: "https://example.com/miami.ics", Label: "Luma Miami", Enabled: true})
	require.NoError(t, err)
	home := SaveEventInput{Ref: "uid-1", EventFields: EventFields{Name: "AI Tinkerers Miami", StartsOn: day("2027-01-14"), City: "Miami", Placement: EventPlacementHome, AudienceFit: ptr(0.9), FitReason: "Builders."}}
	far := SaveEventInput{Ref: "uid-2", EventFields: EventFields{Name: "Some Meetup", StartsOn: day("2027-01-20"), City: "Denver", Placement: EventPlacementUnknown}}
	big := far
	big.Ref, big.Name, big.HighValue, big.PlacementReason = "uid-3", "AI Engineer World's Fair", true, "Where coding-agent builders go; on the rule."

	res, err := f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{home, far, big}})
	require.NoError(t, err)
	require.Len(t, res.Results, 3)
	assert.Equal(t, SaveEventCreated, res.Results[0].Outcome)
	assert.Equal(t, SaveEventFailed, res.Results[1].Outcome, "not home, not a flagship, not judged high-value")
	assert.Equal(t, SaveEventCreated, res.Results[2].Outcome)
	stored, err := f.svc.GetEvent(ctx(), person, res.Results[2].EventID)
	require.NoError(t, err)
	assert.Equal(t, EventPlacementHighValue, stored.Event.Placement)
	assert.Equal(t, EventSourceICal, stored.Event.SourceKind)
	assert.Equal(t, src.ID, stored.Event.SourceID)

	// A re-run with a separately allocated equal fit remains unchanged.
	home.AudienceFit = ptr(*home.AudienceFit)
	res, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{home}})
	require.NoError(t, err)
	assert.Equal(t, SaveEventUnchanged, res.Results[0].Outcome)
	moved := home
	moved.StartsOn = day("2027-01-15")
	res, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{moved}})
	require.NoError(t, err)
	assert.Equal(t, SaveEventUpdated, res.Results[0].Outcome)

	// Past SUGGESTED, a change upstream is a note for a person.
	ev, err := f.svc.GetEvent(ctx(), person, res.Results[0].EventID)
	require.NoError(t, err)
	_, err = f.svc.SetEventStatus(ctx(), person, SetEventStatusInput{ID: ev.Event.ID, ExpectedRevision: ev.Event.Revision, Status: EventRegistered})
	require.NoError(t, err)
	moved.StartsOn = day("2027-01-16")
	res, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{moved}})
	require.NoError(t, err)
	assert.Equal(t, SaveEventNoted, res.Results[0].Outcome)
	ev, err = f.svc.GetEvent(ctx(), person, ev.Event.ID)
	require.NoError(t, err)
	assert.Equal(t, day("2027-01-15"), ev.Event.StartsOn, "a person's event keeps its days")
	assert.Contains(t, ev.Event.NotesMD, "2027-01-15–2027-01-15 → 2027-01-16–2027-01-16")
	res, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: src.ID, Events: []SaveEventInput{moved}})
	require.NoError(t, err)
	assert.Equal(t, SaveEventUnchanged, res.Results[0].Outcome, "noted once")

	// The same event from another source is a duplicate.
	dup := big
	dup.Ref = "https://ai.engineer"
	res, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{Events: []SaveEventInput{dup}})
	require.NoError(t, err)
	assert.Equal(t, SaveEventDuplicate, res.Results[0].Outcome)
	assert.Equal(t, "also listed in the web", res.Results[0].Note)

	_, err = f.svc.SaveEvents(ctx(), agent, SaveEventsInput{SourceID: "nope", Events: []SaveEventInput{home}})
	var link *LinkError
	require.ErrorAs(t, err, &link)
}
