// Copyright (c) 2026 Reliant Labs
package machinepool_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/store"
)

type wakeLog struct{ woken []string }

func (w *wakeLog) WakeMember(_ context.Context, _, daemonID string) error {
	w.woken = append(w.woken, daemonID)
	return nil
}

// A chat for an end user has no machine, so a pool selector in its run takes no
// member, records no placement and wakes nobody, although the same selector
// places the owner's own run on a connected member and wakes a suspended one.
// Nor does a pool that does not exist fail such a run. An owner's chat with no
// machine is placed like any other of theirs: it can be connected to a machine
// while its run goes on.
func TestPlaceRunTakesNoMachineForAnEndUsersChat(t *testing.T) {
	t.Parallel()
	env := newDiskEnv(t)
	env.project("u")
	env.machine("u", "d1", map[string]string{"gate": "1"}, 100)
	env.pool("u", "gate", map[string]string{"gate": "1"})
	waker := &wakeLog{}
	placements := store.NewRunMachinePlacementExtStore(env.ORM)
	activity := machinepool.PlaceRunActivity{Chats: placements, Projects: store.NewProjectExtStore(env.ORM), Placer: env.placer.WithWaker(waker)}
	ctx := context.Background()
	forEndUser := func(chat string) {
		env.exec(`UPDATE chats SET end_user_id = $1, no_machine = true WHERE id = $2`, uuid.NewString(), chat)
	}

	own := env.request("u", "gate", "of-the-owner", machinepool.DiskNeed{})
	got, err := activity.Execute(ctx, own.PlaceRunInput)
	require.NoError(t, err)
	require.Equal(t, "d1", got.DaemonID, "the pool can place")

	without := env.request("u", "gate", "with-no-machine", machinepool.DiskNeed{})
	env.exec(`UPDATE chats SET no_machine = true WHERE id = $1`, "with-no-machine")
	got, err = activity.Execute(ctx, without.PlaceRunInput)
	require.NoError(t, err)
	assert.Equal(t, "d1", got.DaemonID, "an owner's chat with no machine is placed")
	require.Empty(t, waker.woken)

	// The member goes to sleep: the next run of the owner's asks to wake it.
	env.exec(`DELETE FROM daemon_attachment WHERE daemon_id = 'd1'`)
	env.exec(`UPDATE daemons SET lifecycle_phase = 'suspended' WHERE id = 'd1'`)
	asleep := env.request("u", "gate", "of-the-owner-too", machinepool.DiskNeed{})
	got, err = activity.Execute(ctx, asleep.PlaceRunInput)
	require.NoError(t, err)
	require.Empty(t, got.DaemonID)
	require.Equal(t, []string{"d1"}, waker.woken, "the pool wakes a suspended member")

	theirs := env.request("u", "gate", "for-an-end-user", machinepool.DiskNeed{})
	forEndUser("for-an-end-user")
	got, err = activity.Execute(ctx, theirs.PlaceRunInput)
	require.NoError(t, err)
	assert.Equal(t, machinepool.PlaceRunOutput{}, got)
	assert.Equal(t, []string{"d1"}, waker.woken, "no member is woken for an end user")
	_, err = store.GetRunMachinePlacement(ctx, env.ORM, "for-an-end-user", "")
	assert.Error(t, err, "no placement is recorded")

	missing := env.request("u", "nope", "of-the-owner-missing", machinepool.DiskNeed{})
	_, err = activity.Execute(ctx, missing.PlaceRunInput)
	require.Error(t, err, "an owner's run fails on a pool that does not exist")
	theirs = env.request("u", "nope", "for-an-end-user-missing", machinepool.DiskNeed{})
	forEndUser("for-an-end-user-missing")
	got, err = activity.Execute(ctx, theirs.PlaceRunInput)
	require.NoError(t, err)
	assert.Equal(t, machinepool.PlaceRunOutput{}, got)
}
