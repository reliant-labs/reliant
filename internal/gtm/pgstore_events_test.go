// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// gtm_events, gtm_event_contacts and gtm_event_sources over a migrated
// Postgres: the same-org links come back as LinkErrors, an event is held
// once per name and first day and once per source record, the days are
// read and filtered as dates, deletes cascade or unlink as the migration
// says, and the event preferences share the settings row's revision
// without touching its other settings.
func TestPGStoreEvents(t *testing.T) {
	testEventStore(t, NewStore(storetest.New(t).ORM))
}

// The fake store keeps the same rules, so the service's tests over it see
// what the database would do.
func TestFakeStoreEvents(t *testing.T) {
	testEventStore(t, newFakeStore())
}

func day(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func testEventStore(t *testing.T, st Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	agent, person := string(WrittenByAgent), string(WrittenByPerson)

	event := func(org, name, starts string) *store.GtmEvent {
		return &store.GtmEvent{
			OrgID: org, Name: name, StartsOn: day(starts), EndsOn: day(starts),
			Placement: string(EventPlacementUnknown), Status: string(EventSuggested), SourceKind: string(EventSourcePerson),
			CreatedBy: "u", CreatedByKind: agent, UpdatedBy: "u", UpdatedByKind: agent,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
	}
	contact := func(org, id string) *store.GtmContact {
		row := &store.GtmContact{ID: id, OrgID: org, Name: "Ana Ruiz", Source: string(SourcePerson),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateContact(ctx, row))
		return row
	}
	campaignA := &store.GtmCampaign{OrgID: orgA, Name: "Events", Status: string(CampaignDraft), Revision: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateCampaign(ctx, campaignA))
	campaignB := &store.GtmCampaign{OrgID: orgB, Name: "Events", Status: string(CampaignDraft), Revision: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateCampaign(ctx, campaignB))

	kcd := event(orgA, "KCD Florida", "2027-02-19")
	kcd.CampaignID = &campaignA.ID
	require.NoError(t, st.CreateEvent(ctx, kcd))
	require.NotEmpty(t, kcd.ID)

	t.Run("days read back as the same dates", func(t *testing.T) {
		got, err := st.GetEvent(ctx, orgA, kcd.ID)
		require.NoError(t, err)
		assert.Equal(t, "2027-02-19", dateOf(got.StartsOn))
		assert.Equal(t, "2027-02-19", dateOf(got.EndsOn))
		require.NotNil(t, got.NameNorm)
		assert.Equal(t, "kcd florida", *got.NameNorm)
		_, err = st.GetEvent(ctx, orgB, kcd.ID)
		require.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("a link to another org's campaign or source is a LinkError", func(t *testing.T) {
		e := event(orgA, "Elsewhere", "2027-03-01")
		e.CampaignID = &campaignB.ID
		var link *LinkError
		require.ErrorAs(t, st.CreateEvent(ctx, e), &link)
		assert.Equal(t, "campaign_id", link.Field)
		src := &store.GtmEventSource{ID: "src-b", OrgID: orgB, Kind: string(EventSourceICal), URL: "https://example.com/b.ics",
			Source: string(ChannelSourcePerson), CreatedBy: "u", UpdatedBy: "u", Revision: 1, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateEventSource(ctx, src))
		e = event(orgA, "Elsewhere", "2027-03-01")
		e.SourceID = &src.ID
		require.ErrorAs(t, st.CreateEvent(ctx, e), &link)
		assert.Equal(t, "source_id", link.Field)
	})

	t.Run("an event is held once per name and first day, and once per source record", func(t *testing.T) {
		dup := event(orgA, "  kcd   FLORIDA ", "2027-02-19")
		require.ErrorIs(t, st.CreateEvent(ctx, dup), ErrEventExists)
		found, err := st.FindEventByNameDay(ctx, orgA, "KCD  florida", day("2027-02-19"))
		require.NoError(t, err)
		assert.Equal(t, kcd.ID, found.ID)
		_, err = st.FindEventByNameDay(ctx, orgA, "KCD Florida", day("2027-02-20"))
		require.ErrorIs(t, err, ErrNotFound)
		// Another org, or another day, is another event.
		require.NoError(t, st.CreateEvent(ctx, event(orgB, "KCD Florida", "2027-02-19")))
		require.NoError(t, st.CreateEvent(ctx, event(orgA, "KCD Florida", "2028-02-18")))

		a := event(orgA, "AI Tinkerers Miami", "2027-01-14")
		a.SourceKind, a.SourceRef = string(EventSourceICal), "uid-1@lu.ma"
		require.NoError(t, st.CreateEvent(ctx, a))
		b := event(orgA, "AI Tinkerers Miami (renamed)", "2027-01-15")
		b.SourceKind, b.SourceRef = string(EventSourceICal), "uid-1@lu.ma"
		require.ErrorIs(t, st.CreateEvent(ctx, b), ErrEventExists)
		found, err = st.FindEventBySourceRef(ctx, orgA, EventSourceICal, "uid-1@lu.ma")
		require.NoError(t, err)
		assert.Equal(t, a.ID, found.ID)
	})

	t.Run("a high-value event needs its reason", func(t *testing.T) {
		e := event(orgA, "re:Invent", "2027-11-29")
		e.Placement = string(EventPlacementHighValue)
		var v *ValidationError
		require.ErrorAs(t, st.CreateEvent(ctx, e), &v)
		e.PlacementReason = "On the flagship-style list the rule names: platform leads go."
		require.NoError(t, st.CreateEvent(ctx, e))
	})

	t.Run("list filters by overlapping days, status, campaign and CFP", func(t *testing.T) {
		long := event(orgA, "KubeCon Europe", "2027-03-15")
		long.EndsOn = day("2027-03-18")
		long.Status = string(EventRegistered)
		cfp := day("2027-02-04")
		long.CfpDeadline = &cfp
		require.NoError(t, st.CreateEvent(ctx, long))

		names := func(f EventFilter) []string {
			f.OrgID = orgA
			rows, err := st.ListEvents(ctx, f)
			require.NoError(t, err)
			var out []string
			for _, r := range rows {
				out = append(out, r.Name)
			}
			return out
		}
		from, to := day("2027-03-17"), day("2027-04-01")
		assert.Equal(t, []string{"KubeCon Europe"}, names(EventFilter{From: &from, To: &to}))
		from, to = day("2027-02-01"), day("2027-03-15")
		assert.Equal(t, []string{"KCD Florida"}, names(EventFilter{From: &from, To: &to}),
			"an event starting on To's day is outside [From, To)")
		assert.Equal(t, []string{"KubeCon Europe"}, names(EventFilter{Statuses: []EventStatus{EventRegistered}}))
		assert.Equal(t, []string{"KCD Florida"}, names(EventFilter{CampaignID: &campaignA.ID}))
		before := day("2027-02-05")
		assert.Equal(t, []string{"KubeCon Europe"}, names(EventFilter{CFPBefore: &before}))
		before = day("2027-02-04")
		assert.Empty(t, names(EventFilter{CFPBefore: &before}))
		all := names(EventFilter{})
		assert.Equal(t, "AI Tinkerers Miami", all[0], "by first day")
		got, err := st.GetEventsByID(ctx, orgA, []string{long.ID, "missing"})
		require.NoError(t, err)
		require.Len(t, got, 1)
	})

	t.Run("update at revision; source kind and ref are never written", func(t *testing.T) {
		row, err := st.GetEvent(ctx, orgA, kcd.ID)
		require.NoError(t, err)
		row.Status, row.StatusChangedBy, row.StatusChangedByKind = string(EventConsidering), "p", person
		row.StatusChangedAt = &now
		row.SourceKind, row.SourceRef = string(EventSourceRSS), "rewritten"
		row.UpdatedAt = now
		require.NoError(t, st.UpdateEvent(ctx, row, 1))
		require.ErrorIs(t, st.UpdateEvent(ctx, row, 1), ErrRevisionConflict)
		got, err := st.GetEvent(ctx, orgA, kcd.ID)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision)
		assert.Equal(t, string(EventConsidering), got.Status)
		assert.Equal(t, string(EventSourcePerson), got.SourceKind)
		assert.Empty(t, got.SourceRef)
		// A rename onto another event's name and day is refused.
		other := event(orgA, "Refresh Miami Tech Tuesday", "2027-02-19")
		require.NoError(t, st.CreateEvent(ctx, other))
		other.Name = "KCD Florida"
		require.ErrorIs(t, st.UpdateEvent(ctx, other, 1), ErrEventExists)
	})

	t.Run("people met: links, follow-ups and cascades", func(t *testing.T) {
		ana := contact(orgA, "contact-ana")
		bob := contact(orgB, "contact-bob")
		link := func(eventID, contactID string) *store.GtmEventContact {
			return &store.GtmEventContact{OrgID: orgA, EventID: eventID, ContactID: contactID, Role: string(EventRoleMet),
				NoteMd: "Runs their platform team.", CreatedBy: "u", CreatedByKind: person, UpdatedBy: "u",
				Revision: 1, CreatedAt: now, UpdatedAt: now}
		}
		var le *LinkError
		require.ErrorAs(t, st.CreateEventContact(ctx, link(kcd.ID, bob.ID)), &le)
		assert.Equal(t, "contact_id", le.Field)
		require.NoError(t, st.CreateEventContact(ctx, link(kcd.ID, ana.ID)))
		require.ErrorIs(t, st.CreateEventContact(ctx, link(kcd.ID, ana.ID)), ErrRevisionConflict)

		item := &store.GtmItem{OrgID: orgA, Format: string(FormatEmail), Title: "Good to meet you", Status: string(ItemReview),
			Revision: 1, CreatedAt: now, UpdatedAt: now, EventID: &kcd.ID, ContactID: &ana.ID}
		require.NoError(t, st.CreateItem(ctx, item))
		row, err := st.GetEventContact(ctx, orgA, kcd.ID, ana.ID)
		require.NoError(t, err)
		row.FollowUpItemID, row.UpdatedAt = &item.ID, now
		require.NoError(t, st.UpdateEventContact(ctx, row, 1))
		require.ErrorIs(t, st.UpdateEventContact(ctx, row, 1), ErrRevisionConflict)
		got, err := st.ListEventContacts(ctx, EventContactFilter{OrgID: orgA, FollowUpItemID: item.ID})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, ana.ID, got[0].ContactID)
		assert.Equal(t, int32(2), got[0].Revision)

		// The event's items, by event_id.
		items, err := st.ListItems(ctx, ItemFilter{OrgID: orgA, EventID: &kcd.ID})
		require.NoError(t, err)
		require.Len(t, items, 1)

		// Deleting the event unlinks its items and drops its contacts.
		require.NoError(t, st.DeleteEvent(ctx, orgA, kcd.ID))
		require.ErrorIs(t, st.DeleteEvent(ctx, orgA, kcd.ID), ErrNotFound)
		stored, err := st.GetItem(ctx, orgA, item.ID)
		require.NoError(t, err)
		assert.Nil(t, stored.EventID)
		got, err = st.ListEventContacts(ctx, EventContactFilter{OrgID: orgA, ContactID: ana.ID})
		require.NoError(t, err)
		assert.Empty(t, got)

		// Deleting a contact drops its links.
		e := event(orgA, "Miami AI Hub", "2027-01-21")
		require.NoError(t, st.CreateEvent(ctx, e))
		require.NoError(t, st.CreateEventContact(ctx, link(e.ID, ana.ID)))
		ok, err := st.DeleteEventContact(ctx, orgA, e.ID, ana.ID)
		require.NoError(t, err)
		assert.True(t, ok)
		ok, err = st.DeleteEventContact(ctx, orgA, e.ID, ana.ID)
		require.NoError(t, err)
		assert.False(t, ok)
		require.NoError(t, st.CreateEventContact(ctx, link(e.ID, ana.ID)))
		require.NoError(t, st.DeleteContact(ctx, orgA, ana.ID))
		got, err = st.ListEventContacts(ctx, EventContactFilter{OrgID: orgA, EventID: e.ID})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("sources: seeded once per URL, the last read recorded, a delete unlinks", func(t *testing.T) {
		seed := func(id, url string) *store.GtmEventSource {
			return &store.GtmEventSource{ID: id, OrgID: orgA, Kind: string(EventSourceConfsTech), URL: url, Label: "confs.tech",
				Source: string(ChannelSourceSeed), Revision: 1, CreatedAt: now, UpdatedAt: now}
		}
		devops := "https://raw.githubusercontent.com/tech-conferences/conference-data/main/conferences/2027/devops.json"
		require.NoError(t, st.SeedEventSources(ctx, []*store.GtmEventSource{seed("seed-1", devops)}))
		require.NoError(t, st.SeedEventSources(ctx, []*store.GtmEventSource{seed("seed-2", devops)}))
		n, err := st.CountEventSources(ctx, orgA)
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		mine := &store.GtmEventSource{ID: "src-a", OrgID: orgA, Kind: string(EventSourceICal), URL: "https://example.com/miami.ics",
			Source: string(ChannelSourcePerson), CreatedBy: "u", UpdatedBy: "u", Revision: 1, CreatedAt: now.Add(time.Second), UpdatedAt: now}
		require.NoError(t, st.CreateEventSource(ctx, mine))
		dup := *mine
		dup.ID = "src-a2"
		require.ErrorIs(t, st.CreateEventSource(ctx, &dup), ErrEventSourceExists)
		var v *ValidationError
		plain := *mine
		plain.ID, plain.URL = "src-http", "http://example.com/plain.ics"
		require.ErrorAs(t, st.CreateEventSource(ctx, &plain), &v)

		rows, err := st.ListEventSources(ctx, orgA)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		assert.Equal(t, "seed-1", rows[0].ID, "oldest first")
		require.NotNil(t, rows[1].Enabled)
		assert.True(t, *rows[1].Enabled)

		off := false
		mine.Enabled, mine.Label = &off, "Luma Miami"
		require.NoError(t, st.UpdateEventSource(ctx, mine, 1))
		require.ErrorIs(t, st.UpdateEventSource(ctx, mine, 1), ErrRevisionConflict)
		require.NoError(t, st.RecordEventSourceRead(ctx, orgA, mine.ID, EventSourceRead{At: now, Count: 16, Error: ""}))
		require.ErrorIs(t, st.RecordEventSourceRead(ctx, orgB, mine.ID, EventSourceRead{At: now}), ErrNotFound)
		got, err := st.GetEventSource(ctx, orgA, mine.ID)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision, "a read writes no revision")
		assert.Equal(t, int32(16), got.LastCount)
		require.NotNil(t, got.LastReadAt)
		assert.False(t, *got.Enabled)
		assert.Equal(t, "Luma Miami", got.Label)

		e := event(orgA, "hello_miami v0.199", "2027-01-07")
		e.SourceID, e.SourceKind, e.SourceRef = &mine.ID, string(EventSourceICal), "uid-199"
		require.NoError(t, st.CreateEvent(ctx, e))
		require.NoError(t, st.DeleteEventSource(ctx, orgA, mine.ID))
		require.ErrorIs(t, st.DeleteEventSource(ctx, orgA, mine.ID), ErrNotFound)
		stored, err := st.GetEvent(ctx, orgA, e.ID)
		require.NoError(t, err)
		assert.Nil(t, stored.SourceID)
		assert.Equal(t, "uid-199", stored.SourceRef)
	})

	t.Run("event preferences share the settings revision and keep the other settings", func(t *testing.T) {
		lat, lon := 25.76, -80.19
		prefs := &store.GtmOrgSetting{OrgID: orgB, EventHomeLabel: "Miami, FL",
			EventHomeCities: []string{"Miami", "Miami Beach"}, EventHomeLat: &lat, EventHomeLon: &lon, EventHomeRadiusKm: 40,
			EventHomeTimeZone: "America/New_York", EventFlagships: []string{"KubeCon NA"}, EventTopics: []string{"devops"},
			CrmIncludeBodies: true, UpdatedBy: "p", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.PutEventPreferences(ctx, prefs, 0))
		got, err := st.GetOrgSettings(ctx, orgB)
		require.NoError(t, err)
		assert.False(t, got.CrmIncludeBodies, "initial event preferences leave other settings at their defaults")
		require.ErrorIs(t, st.PutEventPreferences(ctx, prefs, 0), ErrRevisionConflict)
		crm := &store.GtmOrgSetting{OrgID: orgB, CrmIncludeBodies: true, UpdatedBy: "p", UpdatedAt: now}
		require.NoError(t, st.PutOrgSettings(ctx, crm, 1))
		got, err = st.GetOrgSettings(ctx, orgB)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision)
		assert.True(t, got.CrmIncludeBodies)
		assert.Equal(t, "Miami, FL", got.EventHomeLabel, "a settings write keeps the event preferences")
		assert.Equal(t, []string{"Miami", "Miami Beach"}, got.EventHomeCities)

		prefs.EventHomeLabel = "South Florida"
		require.ErrorIs(t, st.PutEventPreferences(ctx, prefs, 1), ErrRevisionConflict)
		require.NoError(t, st.PutEventPreferences(ctx, prefs, 2))
		got, err = st.GetOrgSettings(ctx, orgB)
		require.NoError(t, err)
		assert.Equal(t, int32(3), got.Revision)
		assert.True(t, got.CrmIncludeBodies, "an event preferences write keeps the other settings")
		assert.Equal(t, "South Florida", got.EventHomeLabel)
		require.NotNil(t, got.EventHomeLat)
		assert.InDelta(t, 25.76, *got.EventHomeLat, 1e-9)
		assert.Equal(t, int32(40), got.EventHomeRadiusKm)
	})
}
