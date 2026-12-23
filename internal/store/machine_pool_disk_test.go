// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestMachineDisk runs what placement keeps and reads about disk against
// Postgres: the need a firing and a waiter record, and the disk kept on a
// machine for the live runs pools placed there.
func TestMachineDisk(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)

	pool, err := store.PutMachinePool(ctx, env.ORM, &core.MachinePool{UserID: storetest.SeedUserID, Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 8}, uuid.NewString(), now)
	require.NoError(t, err)
	for _, id := range []string{"md-a", "md-b"} {
		host := id
		require.NoError(t, rowreads.Of(env.Repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: storetest.SeedUserID, Hostname: &host}))
	}
	require.NoError(t, store.SetDaemonStorageState(ctx, env.ORM, "md-a", `{"volumes":[]}`))
	trg := newStoreTrigger("trg-disk", "disk", now)
	trg.DaemonID, trg.MachinePoolID = "", pool.ID
	require.NoError(t, store.InsertTrigger(ctx, env.ORM, trg))

	// chat is a chat on daemon with one root run; event, its launch event
	// asking for disk, resolved while it was pending.
	chat := func(id, daemon string, pooled bool, status core.WorkflowStatus) {
		t.Helper()
		c := &db.Chat{ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID, ActiveDaemonID: &daemon,
			State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}
		if pooled {
			c.MachinePoolID = &pool.ID
		}
		require.NoError(t, rowreads.Of(env.Repo).CreateChat(ctx, c))
		require.NoError(t, rowreads.WorkflowsOf(env.Repo).CreateWorkflow(ctx, &db.Workflow{ID: id, ChatID: id, WorkflowName: "pr", Thread: id, Status: status, CreatedAt: now}))
	}
	event := func(id string, disk core.PlacementDisk) {
		t.Helper()
		_, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, newStoreTriggerEvent("ev-"+id, trg.ID, core.TriggerEventPending, now))
		require.NoError(t, err)
		require.NoError(t, store.RecordTriggerEventPlacementDisk(ctx, env.ORM, "ev-"+id, core.PlacementDisk{MinFreeBytes: 1, PerRunBytes: 1}))
		require.NoError(t, store.RecordTriggerEventPlacementDisk(ctx, env.ORM, "ev-"+id, disk), "the latest fire's need stands")
		_, err = env.ORM.Bun().NewRaw(`UPDATE trigger_events SET outcome = 'launched', chat_id = ?0 WHERE id = ?1`, id, "ev-"+id).Exec(ctx)
		require.NoError(t, err)
	}
	place := func(id, daemon string, perRun uint64) {
		t.Helper()
		got, err := store.RecordRunMachinePlacement(ctx, env.ORM, &core.RunMachinePlacement{WorkflowID: id, UserID: storetest.SeedUserID, ChatID: id,
			MachinePoolID: pool.ID, Selector: pool.Selector, DaemonID: daemon, DiskPerRunBytes: perRun})
		require.NoError(t, err)
		require.Equal(t, perRun, got.DiskPerRunBytes)
	}
	const gib = uint64(1) << 30
	need := core.PlacementDisk{MinFreeBytes: 100 * gib, PerRunBytes: 10 * gib}

	chat("live", "md-a", true, core.Active())
	event("live", need)
	chat("both", "md-a", true, core.Active()) // trigger-placed, and placed there by its workflow too: once
	event("both", need)
	place("both", "md-a", 10*gib)
	chat("node", "md-b", false, core.Active()) // its workflow placed it on a; its own machine is b
	event("node", need)
	place("node", "md-a", 5*gib)
	chat("done", "md-a", true, core.Completed())
	event("done", need)
	chat("plain", "md-a", true, core.Active()) // asked for nothing

	rows, err := store.ListMachineDisk(ctx, env.ORM, storetest.SeedUserID, []string{"md-a", "md-b", "gone"})
	require.NoError(t, err)
	require.Equal(t, []core.MachineDiskRow{
		{DaemonID: "md-a", StorageState: `{"volumes":[]}`, ReservedBytes: 25 * gib},
		{DaemonID: "md-b"},
	}, rows)
	rows, err = store.ListMachineDisk(ctx, env.ORM, "someone-else", []string{"md-a", "md-b"})
	require.NoError(t, err)
	require.Empty(t, rows, "another user's machines, named by id")
	rows, err = store.ListMachineDisk(ctx, env.ORM, storetest.SeedUserID, nil)
	require.NoError(t, err)
	require.Empty(t, rows)

	got, err := store.GetChatPlacementDisk(ctx, env.ORM, "live")
	require.NoError(t, err)
	require.Equal(t, &need, got)
	got, err = store.GetChatPlacementDisk(ctx, env.ORM, "plain")
	require.NoError(t, err)
	require.Nil(t, got)

	// A row written with its need (a scheduled firing's) reads back with it;
	// one written without reads back with none.
	for id, disk := range map[string]*core.PlacementDisk{"with": &need, "without": nil} {
		ev := newStoreTriggerEvent("ev-"+id, trg.ID, core.TriggerEventPending, now)
		ev.PlacementDisk = disk
		_, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, ev)
		require.NoError(t, err)
		stored, err := store.GetTriggerEventByDedupe(ctx, env.ORM, ev.Kind, ev.DedupeKey)
		require.NoError(t, err)
		require.Equal(t, disk, stored.PlacementDisk)
	}

	// A waiter carries what it asks for, as it last asked.
	w := core.MachinePoolWaiter{MachinePoolID: pool.ID, Key: "event:ev-with", TriggerEventID: "ev-with", UserID: storetest.SeedUserID, ProjectID: storetest.SeedProjectID}
	for _, disk := range []core.PlacementDisk{need, {MinFreeBytes: 30 * gib}} {
		w.Disk = disk
		require.NoError(t, store.EnrollMachinePoolWaiter(ctx, env.ORM, &w, now))
		ws, err := store.ListMachinePoolWaiters(ctx, env.ORM, pool.ID)
		require.NoError(t, err)
		require.Len(t, ws, 1)
		require.Equal(t, disk, ws[0].Disk)
	}
}
