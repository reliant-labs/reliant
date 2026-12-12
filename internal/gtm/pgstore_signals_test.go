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

// gtm_signal_monitors and gtm_signals over a migrated Postgres: one row per
// (org, source, external id) however often it is inserted, the same-org
// links come back as LinkErrors, a deleted monitor unlinks its signals, the
// list is best score first, and the retention sweep deletes, strips and
// expires by age.
func TestPGStoreSignals(t *testing.T) {
	testSignalStore(t, NewStore(storetest.New(t).ORM))
}

// storetest builds its template from an empty database using the complete
// production migration set. Duplicate signal CREATE TABLE migrations must fail
// that setup rather than being hidden by an already-migrated database.
func TestPGSignalMigrations(t *testing.T) {
	env := storetest.New(t)
	var monitors, signals bool
	err := env.SQL.QueryRowContext(context.Background(), `SELECT
		to_regclass('public.gtm_signal_monitors') IS NOT NULL,
		to_regclass('public.gtm_signals') IS NOT NULL`).Scan(&monitors, &signals)
	require.NoError(t, err)
	assert.True(t, monitors)
	assert.True(t, signals)
}

// Decimal score boundaries must survive a round trip through Postgres,
// both when comparing against a monitor and when filtering the saved score.
func TestPGSignalScoreBoundaries(t *testing.T) {
	svc := New(Deps{Store: NewStore(storetest.New(t).ORM), Gate: allowGate(orgA)})
	monitor, err := svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{
		Name: "Deploys", MinScore: ptr(0.6), Status: SignalMonitorActive,
	})
	require.NoError(t, err)

	saved, err := svc.SaveSignals(ctx(), agent, SaveSignalsInput{
		MonitorID: monitor.ID,
		Signals:   []SignalInput{hnSignal("1", 0.6), hnSignal("2", 0.7), hnSignal("3", 0.69)},
	})
	require.NoError(t, err)
	require.Empty(t, saved.Refused)
	require.Len(t, saved.NewIDs, 3)
	assert.Zero(t, saved.BelowThreshold, "a score equal to the monitor minimum is NEW")

	atThreshold, err := svc.GetSignal(ctx(), person, saved.NewIDs[0])
	require.NoError(t, err)
	assert.Equal(t, SignalNew, atThreshold.Status)
	assert.Equal(t, ptr(0.6), atThreshold.Score)

	listed, err := svc.ListSignals(ctx(), person, ListSignalsInput{MinScore: ptr(0.7)})
	require.NoError(t, err)
	require.Len(t, listed.Signals, 1, "MinScore includes equality and excludes smaller scores")
	assert.Equal(t, "hn:2", listed.Signals[0].ExternalID)
	assert.Equal(t, ptr(0.7), listed.Signals[0].Score)
}

// The fake store keeps the same rules, so the service's tests over it see
// what the database would do.
func TestFakeStoreSignals(t *testing.T) {
	testSignalStore(t, newFakeStore())
}

func testSignalStore(t *testing.T, st Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	agentKind := string(WrittenByAgent)

	monitor := func(org, id string) *store.GtmSignalMonitor {
		row := &store.GtmSignalMonitor{
			ID: id, OrgID: org, Name: "Deploys", Queries: []byte(`{"hn":["deploy my app"]}`), ExcludeTerms: []string{},
			MinScore: ptr(0.6), Status: string(SignalMonitorActive), CreatedBy: "u", CreatedByKind: agentKind,
			UpdatedBy: "u", UpdatedByKind: agentKind, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateSignalMonitor(ctx, row))
		return row
	}
	signal := func(org, id, extID string, score float64, created time.Time) *store.GtmSignal {
		return &store.GtmSignal{
			ID: id, OrgID: org, Source: string(SignalSourceHN), ExternalID: extID, URL: "https://news.ycombinator.com/item?id=1",
			Title: "Where do I deploy a Go app?", Excerpt: "Looking for somewhere", Author: "pg", Score: &score,
			DraftMd: "- talk about it", DraftKind: string(SignalDraftTalkingPoints), Status: string(SignalNew),
			CreatedBy: "u", CreatedByKind: agentKind, Revision: 1, CreatedAt: created, UpdatedAt: created,
		}
	}

	monA := monitor(orgA, "mon-a")
	monitor(orgB, "mon-b")

	t.Run("an insert skips what the org has, per org", func(t *testing.T) {
		first := signal(orgA, "sig-1", "hn:1", 0.9, now)
		first.MonitorID = &monA.ID
		ids, err := st.InsertSignals(ctx, []*store.GtmSignal{first, signal(orgA, "sig-2", "hn:2", 0.7, now)})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"sig-1", "sig-2"}, ids)
		ids, err = st.InsertSignals(ctx, []*store.GtmSignal{signal(orgA, "sig-1b", "hn:1", 0.2, now), signal(orgA, "sig-3", "hn:3", 0.8, now)})
		require.NoError(t, err)
		assert.Equal(t, []string{"sig-3"}, ids, "hn:1 is stored already")
		ids, err = st.InsertSignals(ctx, []*store.GtmSignal{signal(orgB, "sig-b1", "hn:1", 0.9, now)})
		require.NoError(t, err)
		assert.Equal(t, []string{"sig-b1"}, ids, "another org's hn:1 is its own")
		got, err := st.FindSignal(ctx, orgA, SignalSourceHN, "hn:1")
		require.NoError(t, err)
		assert.Equal(t, "sig-1", got.ID)
		require.NotNil(t, got.Score)
		assert.InDelta(t, 0.9, *got.Score, 1e-6)
		stored, err := st.StoredSignalIDs(ctx, orgA, SignalSourceHN, []string{"hn:1", "hn:3", "hn:9"})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"hn:1", "hn:3"}, stored)
		stored, err = st.StoredSignalIDs(ctx, orgA, SignalSourceLobsters, []string{"hn:1"})
		require.NoError(t, err)
		assert.Empty(t, stored, "by source")
	})

	t.Run("a link to another org's row is a LinkError", func(t *testing.T) {
		s := signal(orgA, "sig-x", "hn:99", 0.9, now)
		other := "mon-b"
		s.MonitorID = &other
		_, err := st.InsertSignals(ctx, []*store.GtmSignal{s})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "monitor_id", link.Field)
		_, err = st.FindSignal(ctx, orgA, SignalSourceHN, "hn:99")
		require.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("list is best first; count and digest marks", func(t *testing.T) {
		rows, err := st.ListSignals(ctx, SignalFilter{OrgID: orgA, Statuses: []SignalStatus{SignalNew}})
		require.NoError(t, err)
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		assert.Equal(t, []string{"sig-1", "sig-3", "sig-2"}, ids)
		rows, err = st.ListSignals(ctx, SignalFilter{OrgID: orgA, MinScore: ptr(0.75)})
		require.NoError(t, err)
		assert.Len(t, rows, 2)
		rows, err = st.ListSignals(ctx, SignalFilter{OrgID: orgA, MonitorID: monA.ID})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		n, err := st.CountSignals(ctx, orgA, SignalNew)
		require.NoError(t, err)
		assert.EqualValues(t, 3, n)
		marked, err := st.MarkSignalsDigested(ctx, orgA, []string{"sig-1", "sig-b1"}, now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, marked, "only the org's own")
		marked, err = st.MarkSignalsDigested(ctx, orgA, []string{"sig-1"}, now)
		require.NoError(t, err)
		assert.EqualValues(t, 0, marked, "once")
		rows, err = st.ListSignals(ctx, SignalFilter{OrgID: orgA, Undigested: true})
		require.NoError(t, err)
		assert.Len(t, rows, 2)
	})

	t.Run("an update moves the revision; a stale one conflicts", func(t *testing.T) {
		row, err := st.GetSignal(ctx, orgA, "sig-2")
		require.NoError(t, err)
		row.Status = string(SignalReplied)
		u := "https://news.ycombinator.com/item?id=2"
		row.RepliedURL, row.DecidedBy, row.DecidedAt = &u, "u", &now
		require.NoError(t, st.UpdateSignal(ctx, row, 1))
		got, err := st.GetSignal(ctx, orgA, "sig-2")
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision)
		assert.Equal(t, string(SignalReplied), got.Status)
		require.ErrorIs(t, st.UpdateSignal(ctx, row, 1), ErrRevisionConflict)
	})

	t.Run("a deleted monitor unlinks its signals", func(t *testing.T) {
		require.NoError(t, st.DeleteSignalMonitor(ctx, orgA, monA.ID))
		got, err := st.GetSignal(ctx, orgA, "sig-1")
		require.NoError(t, err)
		assert.Nil(t, got.MonitorID)
		require.ErrorIs(t, st.DeleteSignalMonitor(ctx, orgA, "mon-b"), ErrNotFound, "another org's")
	})

	t.Run("the sweep deletes, strips and expires by age", func(t *testing.T) {
		old := now.Add(-40 * 24 * time.Hour)
		below := signal(orgA, "sig-old-below", "hn:500", 0.1, old)
		below.Status, below.Title, below.Excerpt, below.Author, below.DraftMd = string(SignalBelowThreshold), "", "", "", ""
		fresh := signal(orgA, "sig-new-below", "hn:501", 0.1, now)
		fresh.Status = string(SignalBelowThreshold)
		dismissed := signal(orgA, "sig-old-dismissed", "hn:502", 0.9, old)
		dismissed.Status, dismissed.DecidedAt = string(SignalDismissed), &old
		stale := signal(orgA, "sig-old-new", "hn:503", 0.9, old)
		otherOrg := signal(orgB, "sig-b-old", "hn:503", 0.9, old)
		_, err := st.InsertSignals(ctx, []*store.GtmSignal{below, fresh, dismissed, stale, otherOrg})
		require.NoError(t, err)

		sw, err := st.SweepSignals(ctx, orgA, now)
		require.NoError(t, err)
		assert.Equal(t, SignalSweep{Deleted: 1, Stripped: 1, Expired: 1}, sw)
		_, err = st.GetSignal(ctx, orgA, "sig-old-below")
		require.ErrorIs(t, err, ErrNotFound)
		_, err = st.GetSignal(ctx, orgA, "sig-new-below")
		require.NoError(t, err)
		got, err := st.GetSignal(ctx, orgA, "sig-old-dismissed")
		require.NoError(t, err)
		assert.Empty(t, got.Excerpt)
		assert.Empty(t, got.Author)
		assert.Empty(t, got.DraftMd)
		assert.Equal(t, "Where do I deploy a Go app?", got.Title, "the title stays")
		got, err = st.GetSignal(ctx, orgA, "sig-old-new")
		require.NoError(t, err)
		assert.Equal(t, string(SignalDismissed), got.Status)
		assert.Equal(t, SignalExpiredReason, got.DismissReason)
		got, err = st.GetSignal(ctx, orgB, "sig-b-old")
		require.NoError(t, err)
		assert.Equal(t, string(SignalNew), got.Status, "only the org swept")

		sw, err = st.SweepSignals(ctx, orgA, now)
		require.NoError(t, err)
		assert.Equal(t, SignalSweep{}, sw, "a second sweep finds nothing: the expired one was decided now")
		sw, err = st.SweepSignals(ctx, orgA, now.Add(SignalDismissedTextTTL+time.Hour))
		require.NoError(t, err)
		assert.EqualValues(t, 1, sw.Stripped, "its text goes a TTL after it expired")
	})
}
