// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func seedMachine(t *testing.T, env *storetest.Env, id, user, kind, name string) {
	t.Helper()
	_, err := env.SQL.Exec(`INSERT INTO daemons (id, user_id, hostname, daemon_type, name) VALUES ($1, $2, 'host', $3, $4)`, id, user, kind, name)
	require.NoError(t, err)
}

func TestMachineReadings(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 1, 0, 30, 0, time.UTC)
	for _, id := range []string{"busy", "always-on", "laptop", "long-gone", "alerted", "never"} {
		seedMachine(t, env, id, "ann", "self_hosted", id)
	}
	seedMachine(t, env, "cloud", "ann", "managed", "cloud")
	require.NoError(t, store.SetDaemonStorageState(ctx, env.ORM, "busy", "the disks"))
	full, total, free := 0.3, int64(1000), int64(50)
	record := func(id string, at time.Time, ioFull *float64) {
		t.Helper()
		require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{
			DaemonID: id, UserID: "ann", SampledAt: at, IOFull: ioFull, DiskTotalBytes: &total, DiskFreeBytes: &free, DiskVolume: "home",
		}))
	}
	// Six minutes of samples, the oldest outside the window; one without a
	// pressure reading.
	zero := 0.0
	record("busy", now.Add(-6*time.Minute), &zero)
	for i := range 5 {
		reading := &full
		if i == 2 {
			reading = nil
		}
		record("busy", now.Add(-time.Duration(i)*time.Minute), reading)
	}
	record("cloud", now, nil)
	// A day of samples up to ten minutes ago; and the same but for the night.
	_, err := env.SQL.Exec(`INSERT INTO machine_samples (daemon_id, sampled_at, user_id)
SELECT m, at, 'ann' FROM unnest(ARRAY['always-on', 'laptop']) m,
    generate_series($1::timestamptz - interval '25 hours', $1::timestamptz - interval '10 minutes', interval '1 minute') at
WHERE m = 'always-on' OR at NOT BETWEEN $1::timestamptz - interval '20 hours' AND $1::timestamptz - interval '12 hours'`, now)
	require.NoError(t, err)
	record("long-gone", now.Add(-48*time.Hour), nil)
	record("alerted", now.Add(-48*time.Hour), nil)
	for _, id := range []string{"alerted", "never"} {
		require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, core.MachineAlert{
			ID: "a-" + id, UserID: "ann", DaemonID: id, Kind: core.MachineAlertDisconnected, StartedAt: now, UpdatedAt: now,
		}))
	}

	list, err := store.ListMachineReadings(ctx, env.ORM, now, now.Add(-6*time.Hour), 5*time.Minute, 5*time.Minute)
	require.NoError(t, err)
	got := map[string]core.MachineReading{}
	for _, r := range list {
		got[r.DaemonID] = r
	}
	require.Len(t, got, 6, "not the machine nobody has heard from, unless an alert of it is open")

	busy := got["busy"]
	assert.True(t, busy.SelfHosted)
	assert.True(t, busy.LastAt.Equal(now))
	assert.InDelta(t, 0.3, busy.IOFull, 1e-9)
	assert.Equal(t, 4, busy.IOFullSamples)
	assert.Equal(t, "the disks", busy.StorageState)
	assert.Empty(t, got["cloud"].StorageState)
	assert.Zero(t, busy.ActiveShare, "read only for a silent machine")
	assert.False(t, got["cloud"].SelfHosted)
	assert.Greater(t, got["always-on"].ActiveShare, 0.98)
	assert.InDelta(t, 0.67, got["laptop"].ActiveShare, 0.02)
	assert.True(t, got["never"].LastAt.IsZero())
}

func TestMachineHistory(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	from := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	n := func(v int64) *int64 { return &v }
	for i, s := range []core.MachineSample{
		{CPUs: f(4), Load1: f(8), CPUBusy: f(0.2), IOFull: f(0.01), MemTotalBytes: n(100), MemAvailable: n(40), DiskTotalBytes: n(100), DiskFreeBytes: n(10)},
		{CPUs: f(4), Load1: f(4), CPUBusy: f(0.4), IOFull: f(0.28)},
		{}, {}, {}, // a daemon that sends nothing, in the second step
	} {
		s.DaemonID, s.UserID, s.SampledAt = "m", "ann", from.Add(time.Duration(i)*150*time.Second)
		require.NoError(t, store.RecordMachineSample(ctx, env.ORM, s))
	}
	require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{DaemonID: "other", UserID: "ann", SampledAt: from, CPUBusy: f(1)}))

	got, err := store.MachineHistory(ctx, env.ORM, "ann", "m", from, from.Add(time.Hour), 5*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 3, "no point for a stretch without samples")
	assert.True(t, got[0].At.Equal(from))
	assert.InDelta(t, 0.3, *got[0].CPUBusy, 1e-9)
	assert.InDelta(t, 1.5, *got[0].LoadPerCPU, 1e-9)
	assert.InDelta(t, 0.6, *got[0].MemUsed, 1e-9)
	assert.InDelta(t, 0.9, *got[0].DiskUsed, 1e-9)
	assert.InDelta(t, 0.28, *got[0].IOFull, 1e-9, "the highest, so a short stall shows")
	assert.Nil(t, got[1].CPUBusy)

	pruned, err := store.PruneMachineSamples(ctx, env.ORM, from.Add(6*time.Minute), 2)
	require.NoError(t, err)
	assert.Equal(t, int64(2), pruned, "at most the batch")
}

func TestMachineAlerts(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	seedMachine(t, env, "cicd", "ann", "self_hosted", "cicd")
	seedMachine(t, env, "unnamed", "ann", "self_hosted", "")
	seedMachine(t, env, "bobs", "bob", "self_hosted", "bobs")
	save := func(id, user, machine string, kind core.MachineAlertKind, endedAgo time.Duration) {
		t.Helper()
		a := core.MachineAlert{ID: id, UserID: user, DaemonID: machine, Kind: kind, Value: 0.3, Peak: 0.4, StartedAt: now.Add(-48 * time.Hour), UpdatedAt: now}
		if endedAgo > 0 {
			at := now.Add(-endedAgo)
			a.EndedAt = &at
		}
		require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, a))
	}
	save("open-full", "ann", "cicd", core.MachineAlertDiskFull, 0)
	save("over-full", "ann", "unnamed", core.MachineAlertDiskFull, time.Hour)
	save("over-saturated", "ann", "unnamed", core.MachineAlertDiskSaturated, time.Hour)
	save("old", "ann", "cicd", core.MachineAlertDiskSaturated, 30*time.Hour)
	save("bobs", "bob", "bobs", core.MachineAlertDiskFull, 0)
	save("removed", "ann", "gone", core.MachineAlertDisconnected, 0)

	names := func(alerts []core.MachineAlert, err error) map[string]string {
		t.Helper()
		require.NoError(t, err)
		out := map[string]string{}
		for _, a := range alerts {
			out[a.ID] = a.DaemonName
		}
		return out
	}
	assert.Equal(t, map[string]string{"open-full": "cicd", "over-saturated": "host"},
		names(store.ListInboxMachineAlerts(ctx, env.ORM, "ann", now.Add(-24*time.Hour))),
		"theirs, open or over today, but no full disk that has room again and no removed machine")
	assert.Len(t, names(store.ListMachineAlerts(ctx, env.ORM, "ann", "cicd", now.Add(-7*24*time.Hour), 10)), 2)

	// A second open alert of the same machine, kind and volume is refused.
	require.Error(t, store.SaveMachineAlert(ctx, env.ORM, core.MachineAlert{
		ID: "twin", UserID: "ann", DaemonID: "cicd", Kind: core.MachineAlertDiskFull, StartedAt: now, UpdatedAt: now,
	}))
	// Saved again by its id, an alert ends.
	save("open-full", "ann", "cicd", core.MachineAlertDiskFull, time.Minute)
	require.NoError(t, store.EndAlertsOfRemovedMachines(ctx, env.ORM, now))
	current := names(store.ListCurrentMachineAlerts(ctx, env.ORM, now.Add(-30*time.Minute)))
	assert.Contains(t, current, "removed", "it has just ended")
	assert.Contains(t, current, "bobs")
	assert.NotContains(t, current, "old")

	n, err := store.PruneMachineAlerts(ctx, env.ORM, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
}

// What wrote during an alert is added up over its minutes, and names only the
// owner's own chats.
func TestMachineWriters(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	at := time.Date(2026, 12, 26, 0, 30, 0, 0, time.UTC)
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
VALUES ('mine', 'Nightly build', $1, 'ann', $2, $2, $2), ('theirs', 'Secret', $1, 'bob', $2, $2, $2)`, storetest.SeedProjectID, at)
	record := func(user string, minute int, writers ...core.DiskWriter) {
		t.Helper()
		require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{
			DaemonID: "m1", UserID: user, SampledAt: at.Add(time.Duration(minute) * time.Minute), Writers: writers,
		}))
	}
	chat := func(id string, n int64) core.DiskWriter {
		return core.DiskWriter{Kind: core.DiskWriterChat, ChatID: id, Bytes: n}
	}
	postgres := core.DiskWriter{Kind: core.DiskWriterContainer, Name: "postgres", Bytes: 40}
	record("ann", 0, chat("mine", 9999)) // the window starts after it
	record("ann", 1, chat("mine", 30), postgres)
	record("ann", 2)
	record("ann", 3, chat("mine", 30), chat("theirs", 20), core.DiskWriter{Kind: core.DiskWriterReliant, Bytes: 1})
	record("bob", 4, chat("theirs", 9999)) // when the machine was another's
	record("ann", 20, postgres)

	got, err := store.MachineWriters(ctx, env.ORM, "ann", "m1", []core.WriterWindow{
		{ID: "first", From: at, To: at.Add(5 * time.Minute)},
		{ID: "quiet", From: at.Add(6 * time.Minute), To: at.Add(9 * time.Minute)},
		{ID: "second", From: at.Add(10 * time.Minute), To: at.Add(20 * time.Minute)},
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, map[string][]core.DiskWriter{
		"first": {
			{Kind: core.DiskWriterChat, ChatID: "mine", ChatTitle: "Nightly build", Bytes: 60},
			postgres,
			{Kind: core.DiskWriterChat, Bytes: 20},
		},
		"second": {postgres},
	}, got)

	mustExec(t, env, `UPDATE chats SET org_id = 'acme' WHERE id = 'mine'`)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want core.DiskWriter
	}{
		{"live member", authz.WithMembership(ctx, liveOrgs{"ann/acme": true}), core.DiskWriter{Kind: core.DiskWriterChat, ChatID: "mine", ChatTitle: "Nightly build", Bytes: 60}},
		{"departed member", authz.WithMembership(ctx, liveOrgs{}), core.DiskWriter{Kind: core.DiskWriterChat, Bytes: 60}},
		{"another credential org", authz.WithCredentialOrg(authz.WithMembership(ctx, liveOrgs{"ann/acme": true}), "elsewhere"), core.DiskWriter{Kind: core.DiskWriterChat, Bytes: 60}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.MachineWriters(tc.ctx, env.ORM, "ann", "m1", []core.WriterWindow{
				{ID: "first", From: at, To: at.Add(5 * time.Minute)},
			}, 3)
			require.NoError(t, err)
			require.Len(t, got["first"], 3)
			assert.Equal(t, tc.want, got["first"][0])
			assert.Equal(t, postgres, got["first"][1], "other writers keep their bytes")
		})
	}

	none, err := store.MachineWriters(ctx, env.ORM, "ann", "m1", nil, 3)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// A machine that is registered again under another owner starts anew: what it
// reported, and what was wrong with it, stays the previous owner's.
func TestMachineOfAnotherOwner(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	full := 0.9
	seedMachine(t, env, "m", "ann", "self_hosted", "m")
	for i := range 5 {
		require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{
			DaemonID: "m", UserID: "ann", SampledAt: now.Add(-time.Duration(i+1) * time.Minute), IOFull: &full,
		}))
	}
	alert := core.MachineAlert{ID: "anns", UserID: "ann", DaemonID: "m", Kind: core.MachineAlertDiskSaturated, StartedAt: now, UpdatedAt: now}
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, alert))
	mustExec(t, env, `DELETE FROM daemons WHERE id = 'm'`)
	seedMachine(t, env, "m", "bob", "self_hosted", "m")
	points, err := store.MachineHistory(ctx, env.ORM, "bob", "m", now.Add(-time.Hour), now.Add(time.Minute), time.Minute)
	require.NoError(t, err)
	assert.Empty(t, points)
	inbox, err := store.ListInboxMachineAlerts(ctx, env.ORM, "bob", now.Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, inbox)
	quiet := 0.01
	require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{DaemonID: "m", UserID: "bob", SampledAt: now, IOFull: &quiet}))

	points, err = store.MachineHistory(ctx, env.ORM, "bob", "m", now.Add(-time.Hour), now.Add(time.Minute), time.Minute)
	require.NoError(t, err)
	assert.Len(t, points, 1)
	alerts, err := store.ListMachineAlerts(ctx, env.ORM, "bob", "m", now.Add(-time.Hour), 10)
	require.NoError(t, err)
	assert.Empty(t, alerts)
	readings, err := store.ListMachineReadings(ctx, env.ORM, now, now.Add(-time.Hour), 10*time.Minute, 5*time.Minute)
	require.NoError(t, err)
	require.Len(t, readings, 1)
	assert.Equal(t, "bob", readings[0].UserID)
	assert.Equal(t, 1, readings[0].IOFullSamples)
	assert.InDelta(t, quiet, readings[0].IOFull, 1e-9)

	// Not even by its id is the previous owner's alert changed.
	stolen := alert
	stolen.UserID, stolen.Value = "bob", 0.7
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, stolen))
	theirs, err := store.ListMachineAlerts(ctx, env.ORM, "ann", "m", now.Add(-time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, theirs, 1)
	assert.Zero(t, theirs[0].Value)

	// It ends, which makes room for one of the new owner's.
	require.NoError(t, store.EndAlertsOfRemovedMachines(ctx, env.ORM, now))
	alert.ID, alert.UserID = "bobs", "bob"
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, alert))
	require.NoError(t, store.EndAlertsOfRemovedMachines(ctx, env.ORM, now))
	alerts, err = store.ListMachineAlerts(ctx, env.ORM, "bob", "m", now.Add(-time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, alerts, 1)
	assert.Nil(t, alerts[0].EndedAt)
}
