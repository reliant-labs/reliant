// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

// Two movers into one gap take different positions: the second reads the lane
// only after the first has committed. The history table is held so that each
// mover stops after it has placed its task and before it commits.
func TestMoveTask_MoversIntoOneGapDoNotShareAPosition(t *testing.T) {
	w := newWorld(t)
	a := w.task(ann, "a", work.CategoryReady)
	w.task(ann, "b", work.CategoryReady)
	c := w.task(ann, "c", work.CategoryTriage)
	d := w.task(ann, "d", work.CategoryTriage)

	held, err := w.env.SQL.BeginTx(w.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = held.Rollback() }()
	_, err = held.ExecContext(w.ctx, `LOCK TABLE work_events IN EXCLUSIVE MODE`)
	require.NoError(t, err)

	var wg sync.WaitGroup
	for _, task := range []work.Task{c, d} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.svc.MoveTask(w.ctx, ann, work.MoveTaskInput{TaskID: task.ID, ExpectedVersion: task.Version, LaneID: a.LaneID, AfterTaskID: a.ID})
			assert.NoError(t, err)
		}()
	}
	testkit.Eventually(t, "both movers wait on a lock", func() bool {
		var blocked int
		err := w.env.SQL.QueryRowContext(w.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&blocked)
		return err == nil && blocked == 2
	})
	require.NoError(t, held.Commit())
	wg.Wait()

	assert.NotEqual(t, w.get(ann, c.ID).Task.Position, w.get(ann, d.ID).Task.Position)
}
