// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mau is a November MAU snapshot input.
func mau(v float64) UpsertMetricSnapshotInput {
	return UpsertMetricSnapshotInput{
		MetricKey: ptr("MAU"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(v),
	}
}

func TestMetricSnapshots_Provenance(t *testing.T) {
	t.Run("a person's record is verified by them", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.UpsertMetricSnapshot(ctx(), person, mau(120))
		require.NoError(t, err)
		assert.True(t, res.Created)
		got := res.Snapshot
		assert.Equal(t, "mau", got.MetricKey, "the key is normalized")
		assert.Equal(t, "2026-11-01", got.PeriodStart)
		assert.Equal(t, "2026-11-30", got.PeriodEnd)
		assert.Equal(t, MetricSnapshotVerified, got.Status)
		assert.Equal(t, person.UserID, got.VerifiedBy)
		require.NotNil(t, got.VerifiedAt)
		assert.Equal(t, WrittenByPerson, got.RecordedByKind)
	})
	t.Run("a person may record an unverified value", func(t *testing.T) {
		f := newFixture(t)
		in := mau(120)
		in.Status = ptr(MetricSnapshotUnverified)
		res, err := f.svc.UpsertMetricSnapshot(ctx(), person, in)
		require.NoError(t, err)
		assert.Equal(t, MetricSnapshotUnverified, res.Snapshot.Status)
		assert.Empty(t, res.Snapshot.VerifiedBy)
	})
	t.Run("an agent's record is unverified and names its source", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.UpsertMetricSnapshot(ctx(), agent, mau(120))
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "source", ve.Field)

		in := mau(120)
		in.Source = ptr("  Stripe export pasted in chat  ")
		res, err := f.svc.UpsertMetricSnapshot(ctx(), agent, in)
		require.NoError(t, err)
		assert.Equal(t, MetricSnapshotUnverified, res.Snapshot.Status)
		assert.Equal(t, "Stripe export pasted in chat", res.Snapshot.Source)
		assert.Equal(t, WrittenByAgent, res.Snapshot.RecordedByKind)
		assert.Equal(t, agent.ChatID, res.Snapshot.RecordedChatID)

		_, err = f.svc.UpsertMetricSnapshot(ctx(), agent, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, Source: ptr("")})
		require.ErrorAs(t, err, &ve, "an edit cannot drop the agent's source")
		assert.Equal(t, "source", ve.Field)
	})
	t.Run("only a person verifies or retires", func(t *testing.T) {
		f := newFixture(t)
		in := mau(120)
		in.Source = ptr("dashboard")
		in.Status = ptr(MetricSnapshotVerified)
		_, err := f.svc.UpsertMetricSnapshot(ctx(), agent, in)
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)

		in.Status = nil
		res, err := f.svc.UpsertMetricSnapshot(ctx(), agent, in)
		require.NoError(t, err)
		_, err = f.svc.UpsertMetricSnapshot(ctx(), agent, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, Status: ptr(MetricSnapshotRetired)})
		require.ErrorAs(t, err, &po)

		v, err := f.svc.UpsertMetricSnapshot(ctx(), person, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, Status: ptr(MetricSnapshotVerified)})
		require.NoError(t, err)
		assert.Equal(t, MetricSnapshotVerified, v.Snapshot.Status)
		assert.Equal(t, person.UserID, v.Snapshot.VerifiedBy)
		assert.Equal(t, WrittenByAgent, v.Snapshot.RecordedByKind, "who recorded it never changes")

		_, err = f.svc.UpsertMetricSnapshot(ctx(), agent, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 2, Value: ptr(130.0)})
		require.ErrorAs(t, err, &po, "a verified value is no longer the agent's to change")
	})
	t.Run("an agent never edits a person's record", func(t *testing.T) {
		f := newFixture(t)
		in := mau(120)
		in.Status = ptr(MetricSnapshotUnverified)
		res, err := f.svc.UpsertMetricSnapshot(ctx(), person, in)
		require.NoError(t, err)
		_, err = f.svc.UpsertMetricSnapshot(ctx(), agent, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, Value: ptr(1.0), Source: ptr("x")})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)
	})
}

func TestMetricSnapshots_VerifiedContentEdits(t *testing.T) {
	for name, edit := range map[string]UpsertMetricSnapshotInput{
		"unit only":   {Unit: ptr("USD")},
		"source only": {Source: ptr("corrected export")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			in := mau(100)
			in.Unit = ptr("users")
			in.Source = ptr("dashboard")
			created, err := f.svc.UpsertMetricSnapshot(ctx(), person, in)
			require.NoError(t, err)
			require.NotNil(t, created.Snapshot.VerifiedAt)

			f.advance(time.Hour)
			editor := person
			editor.UserID = "another-person"
			edit.ID = created.Snapshot.ID
			edit.ExpectedRevision = created.Snapshot.Revision
			updated, err := f.svc.UpsertMetricSnapshot(ctx(), editor, edit)
			require.NoError(t, err)
			assert.Equal(t, MetricSnapshotVerified, updated.Snapshot.Status)
			assert.Equal(t, editor.UserID, updated.Snapshot.VerifiedBy)
			require.NotNil(t, updated.Snapshot.VerifiedAt)
			assert.Equal(t, f.now, *updated.Snapshot.VerifiedAt)
			assert.True(t, updated.Snapshot.VerifiedAt.After(*created.Snapshot.VerifiedAt))
			assert.Equal(t, created.Snapshot.Value, updated.Snapshot.Value)
			assert.Equal(t, person.UserID, updated.Snapshot.RecordedBy)
			if edit.Unit != nil {
				assert.Equal(t, *edit.Unit, updated.Snapshot.Unit)
				assert.Equal(t, created.Snapshot.Source, updated.Snapshot.Source)
			} else {
				assert.Equal(t, *edit.Source, updated.Snapshot.Source)
				assert.Equal(t, created.Snapshot.Unit, updated.Snapshot.Unit)
			}
		})
	}
}

func TestMetricSnapshots_OneLiveValuePerPeriod(t *testing.T) {
	f := newFixture(t)
	first, err := f.svc.UpsertMetricSnapshot(ctx(), person, mau(120))
	require.NoError(t, err)
	_, err = f.svc.UpsertMetricSnapshot(ctx(), person, mau(125))
	require.ErrorIs(t, err, ErrMetricSnapshotExists)

	_, err = f.svc.UpsertMetricSnapshot(ctx(), person, UpsertMetricSnapshotInput{ID: first.Snapshot.ID, ExpectedRevision: 1, Status: ptr(MetricSnapshotRetired)})
	require.NoError(t, err)
	second, err := f.svc.UpsertMetricSnapshot(ctx(), person, mau(125))
	require.NoError(t, err, "retiring frees the period")

	_, err = f.svc.UpsertMetricSnapshot(ctx(), person, UpsertMetricSnapshotInput{ID: first.Snapshot.ID, ExpectedRevision: 2, Status: ptr(MetricSnapshotVerified)})
	require.ErrorIs(t, err, ErrMetricSnapshotExists, "un-retiring onto a live value")

	list, err := f.svc.ListMetricSnapshots(ctx(), person, ListMetricSnapshotsInput{})
	require.NoError(t, err)
	require.Len(t, list.Snapshots, 1)
	assert.Equal(t, second.Snapshot.ID, list.Snapshots[0].ID)

	all, err := f.svc.ListMetricSnapshots(ctx(), person, ListMetricSnapshotsInput{IncludeRetired: true})
	require.NoError(t, err)
	assert.Len(t, all.Snapshots, 2)
}

func TestMetricSnapshots_Validation(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		in    UpsertMetricSnapshotInput
		field string
	}{
		"a key with symbols":   {UpsertMetricSnapshotInput{MetricKey: ptr("mau!"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(1.0)}, "metric_key"},
		"a key with a digit":   {UpsertMetricSnapshotInput{MetricKey: ptr("1mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(1.0)}, "metric_key"},
		"an impossible date":   {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-02-30"), PeriodEnd: ptr("2026-03-01"), Value: ptr(1.0)}, "period_start"},
		"an end before start":  {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-30"), PeriodEnd: ptr("2026-11-01"), Value: ptr(1.0)}, "period_end"},
		"no value":             {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30")}, "value"},
		"not a number":         {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(math.NaN())}, "value"},
		"infinite":             {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(math.Inf(1))}, "value"},
		"a retired new record": {UpsertMetricSnapshotInput{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(1.0), Status: ptr(MetricSnapshotRetired)}, "status"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.UpsertMetricSnapshot(ctx(), person, tc.in)
			var ve *ValidationError
			require.ErrorAs(t, err, &ve)
			assert.Equal(t, tc.field, ve.Field)
		})
	}

	t.Run("the metric and period never change", func(t *testing.T) {
		res, err := f.svc.UpsertMetricSnapshot(ctx(), person, mau(1))
		require.NoError(t, err)
		_, err = f.svc.UpsertMetricSnapshot(ctx(), person, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, PeriodEnd: ptr("2026-12-31")})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "period_end", ve.Field)
		same, err := f.svc.UpsertMetricSnapshot(ctx(), person, UpsertMetricSnapshotInput{ID: res.Snapshot.ID, ExpectedRevision: 1, MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), Value: ptr(2.0)})
		require.NoError(t, err, "restating the stored metric and period is fine")
		assert.InDelta(t, 2.0, same.Snapshot.Value, 0)
	})
}

func TestMetricSnapshots_List(t *testing.T) {
	f := newFixture(t)
	for _, in := range []UpsertMetricSnapshotInput{
		{MetricKey: ptr("mau"), PeriodStart: ptr("2026-10-01"), PeriodEnd: ptr("2026-10-31"), Value: ptr(100.0)},
		{MetricKey: ptr("mau"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(120.0)},
		{MetricKey: ptr("revenue_usd"), PeriodStart: ptr("2026-11-01"), PeriodEnd: ptr("2026-11-30"), Value: ptr(500.0), Unit: ptr("USD")},
	} {
		_, err := f.svc.UpsertMetricSnapshot(ctx(), person, in)
		require.NoError(t, err)
	}
	all, err := f.svc.ListMetricSnapshots(ctx(), person, ListMetricSnapshotsInput{})
	require.NoError(t, err)
	require.Len(t, all.Snapshots, 3)
	assert.Equal(t, []string{"mau", "revenue_usd", "mau"}, []string{all.Snapshots[0].MetricKey, all.Snapshots[1].MetricKey, all.Snapshots[2].MetricKey}, "latest period first, then by metric")

	nov, err := f.svc.ListMetricSnapshots(ctx(), person, ListMetricSnapshotsInput{MetricKey: "MAU", From: "2026-11-15", To: "2026-11-20"})
	require.NoError(t, err)
	require.Len(t, nov.Snapshots, 1, "a period overlapping the window")
	assert.InDelta(t, 120.0, nov.Snapshots[0].Value, 0)

	_, err = f.svc.ListMetricSnapshots(ctx(), person, ListMetricSnapshotsInput{From: "2026-11-20", To: "2026-11-01"})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)

	other, err := f.svc.ListMetricSnapshots(ctx(), Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}, ListMetricSnapshotsInput{})
	require.NoError(t, err)
	assert.Empty(t, other.Snapshots, "another org's snapshots are never listed")
}
