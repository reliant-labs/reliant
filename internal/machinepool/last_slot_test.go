// Copyright (c) 2025 Reliant Labs
package machinepool_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// lastSlotSeed is a pool of one connected, verified member that takes two
// runs. One is running there, beside a finished one, so one slot is left.
const lastSlotSeed = `
INSERT INTO daemons (id, user_id, labels, created_at, updated_at) VALUES ('ls-a', 'test-user', '{"pool": "ls"}', now(), now());
INSERT INTO daemon_attachment (daemon_id, user_id, source, attached_at, last_stream_activity) VALUES ('ls-a', 'test-user', 'inbound', now() - interval '1 hour', now());
INSERT INTO machine_pools (id, user_id, name, selector, min_members, max_members, member_size, max_runs_per_member, created_at, updated_at)
VALUES ('ls-pool', 'test-user', 'ls', '{"pool": "ls"}', 0, 0, '', 2, now(), now());
INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine, machine_pool_id, active_daemon_id)
SELECT id, 'run', 'test-project', 'test-user', 1, now(), now(), now(), 0, false, 'ls-pool', 'ls-a' FROM (VALUES ('ls-running'), ('ls-done')) c(id);
INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id) VALUES
    ('ls-running', 'ls-running', 'wf', 'ls-running', now(), 2, 0, 'test-user'),
    ('ls-done', 'ls-done', 'wf', 'ls-done', now(), 3, 1, 'test-user')`

const contenders = 8

// race runs fn for each contender at once and returns their results.
func race[T any](fn func(i int) T) []T {
	out := make([]T, contenders)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range contenders {
		wg.Go(func() {
			<-start
			out[i] = fn(i)
		})
	}
	close(start)
	wg.Wait()
	return out
}

// Launches racing for a member's last slot take it one at a time: the count
// each makes under the pool's row lock sees the run the one before it
// committed, so exactly one gets the slot.
func TestSlotGuard_OneLaunchTakesTheLastSlot(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	_, err := env.SQL.ExecContext(ctx, lastSlotSeed)
	require.NoError(t, err)
	pools := store.NewMachinePoolExtStore(env.ORM)
	placer := machinepool.NewPlacer(pools)
	row, err := pools.GetMachinePoolForUser(ctx, storetest.SeedUserID, "ls-pool")
	require.NoError(t, err)

	busy := errors.New("declined")
	errs := race(func(i int) error {
		// As a trigger's launch does: the guard, then the chat and its run,
		// in one transaction.
		return env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			reason, err := placer.SlotGuard(machinepool.PoolFromCore(row), machinepool.Member{DaemonID: "ls-a"})(ctx)
			if err != nil {
				return err
			}
			if reason != "" {
				return fmt.Errorf("%w: %s", busy, reason)
			}
			id := fmt.Sprintf("ls-launch-%d", i)
			if _, err := env.ORM.Bun().NewRaw(`INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine, machine_pool_id, active_daemon_id)
				VALUES (?, 'run', 'test-project', 'test-user', 1, now(), now(), now(), 0, false, 'ls-pool', 'ls-a')`, id).Exec(ctx); err != nil {
				return err
			}
			_, err = env.ORM.Bun().NewRaw(`INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id)
				VALUES (?0, ?0, 'wf', ?0, now(), 1, 0, 'test-user')`, id).Exec(ctx)
			return err
		})
	})

	launched := 0
	for _, err := range errs {
		if err == nil {
			launched++
			continue
		}
		assert.ErrorIs(t, err, busy)
		assert.ErrorContains(t, err, machinepool.MemberBusy)
	}
	assert.Equal(t, 1, launched, "one launch takes the last slot")
	n, err := pools.CountMachinePoolMemberLiveRuns(ctx, "ls-pool", "ls-a")
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the member is at its limit, not past it")
}

// Workflow runs racing for the last slot do the same, through PlaceRun.
func TestPlaceRun_OneRunTakesTheLastSlot(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	_, err := env.SQL.ExecContext(ctx, lastSlotSeed)
	require.NoError(t, err)
	// The member has the project, seen since it connected, and its catalog.
	require.NoError(t, store.AttachProjectDaemon(ctx, env.ORM, storetest.SeedProjectID, "ls-a", "/srv/a", nil))
	workflows := `[]`
	_, err = env.SQL.ExecContext(ctx, `INSERT INTO project_machine_catalogs (project_id, daemon_id, workflows_json, presets_json, pushed_at, updated_at) VALUES ('test-project', 'ls-a', $1, $1, now(), now())`, workflows)
	require.NoError(t, err)
	for i := range contenders {
		_, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine)
			VALUES ($1, 'run', 'test-project', 'test-user', 1, now(), now(), now(), 0, false)`, fmt.Sprintf("ls-run-%d", i))
		require.NoError(t, err)
		_, err = env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id)
			VALUES ($1, $1, 'wf', $1, now(), 2, 0, 'test-user')`, fmt.Sprintf("ls-run-%d", i))
		require.NoError(t, err)
	}

	pools := store.NewMachinePoolExtStore(env.ORM)
	placer := machinepool.NewRunPlacer(pools, store.NewRunMachinePlacementExtStore(env.ORM), env.ORM)
	type result struct {
		out machinepool.PlaceRunOutput
		err error
	}
	results := race(func(i int) result {
		id := fmt.Sprintf("ls-run-%d", i)
		out, err := placer.PlaceRun(ctx, machinepool.RunRequest{
			PlaceRunInput: machinepool.PlaceRunInput{ChatID: id, WorkflowID: id, Pool: "ls"},
			UserID:        storetest.SeedUserID, ProjectID: storetest.SeedProjectID,
		})
		return result{out, err}
	})

	placed := 0
	for _, r := range results {
		require.NoError(t, r.err)
		if r.out.DaemonID == "ls-a" {
			placed++
			continue
		}
		assert.True(t, r.out.Waiting, "a run that lost the slot waits: %+v", r.out)
	}
	assert.Equal(t, 1, placed, "one run takes the last slot")
	n, err := pools.CountMachinePoolMemberLiveRuns(ctx, "ls-pool", "ls-a")
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the member is at its limit, not past it")
}
