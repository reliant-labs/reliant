// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestMachineDrives(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	get := func(user string) core.MachineDrives {
		t.Helper()
		d, err := store.GetMachineDrives(ctx, env.ORM, user, "m")
		require.NoError(t, err)
		return d
	}
	assert.Zero(t, get("ann"), "off, and nothing reported")

	require.NoError(t, store.RecordMachineDrives(ctx, env.ORM, "ann", "m", "first"))
	assert.False(t, get("ann").SudoAllowed, "a report allows nothing")
	require.NoError(t, store.SetMachineDriveSudo(ctx, env.ORM, "ann", "m", true))
	require.NoError(t, store.RecordMachineDrives(ctx, env.ORM, "ann", "m", "second"))
	assert.Equal(t, core.MachineDrives{DaemonID: "m", UserID: "ann", Report: "second", SudoAllowed: true}, get("ann"))
	assert.Zero(t, get("bob"), "another person's machine")

	// The monitor reads it with the machine's samples.
	seedMachine(t, env, "m", "ann", "self_hosted", "cicd")
	now := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{DaemonID: "m", UserID: "ann", SampledAt: now}))
	list, err := store.ListMachineReadings(ctx, env.ORM, now, now.Add(-time.Hour), time.Minute, time.Minute)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "second", list[0].DriveReport)

	// What one owner allowed does not hold for the next.
	require.NoError(t, store.RecordMachineDrives(ctx, env.ORM, "bob", "m", "bobs"))
	assert.Equal(t, core.MachineDrives{DaemonID: "m", UserID: "bob", Report: "bobs"}, get("bob"))
	require.NoError(t, store.SetMachineDriveSudo(ctx, env.ORM, "bob", "m", true))
	require.NoError(t, store.SetMachineDriveSudo(ctx, env.ORM, "ann", "m", false))
	assert.Equal(t, core.MachineDrives{DaemonID: "m", UserID: "ann"}, get("ann"), "nor does she see his report")
}

// Two drives of one machine can be wrong in the same way at once.
func TestMachineAlertsPerDrive(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	seedMachine(t, env, "m", "ann", "self_hosted", "cicd")
	alert := func(id, drive string) core.MachineAlert {
		return core.MachineAlert{ID: id, UserID: "ann", DaemonID: "m", Kind: core.MachineAlertDriveWorn, Volume: drive, StartedAt: now, UpdatedAt: now}
	}
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, alert("a", "nvme0n1")))
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, alert("b", "nvme1n1")))
	require.Error(t, store.SaveMachineAlert(ctx, env.ORM, alert("c", "nvme1n1")))

	over := alert("a", "nvme0n1")
	over.EndedAt = &now
	require.NoError(t, store.SaveMachineAlert(ctx, env.ORM, over))
	listed, err := store.ListInboxMachineAlerts(ctx, env.ORM, "ann", now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, listed, 1, "a drive's alert that is over leaves the Inbox")
	assert.Equal(t, "b", listed[0].ID)
}
