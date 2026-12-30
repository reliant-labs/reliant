// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/store"
)

// purgedRuns ends the runs a purge asks it to, failing for those in fail.
type purgedRuns struct {
	mu   sync.Mutex
	fail map[string]error
	// asked are the runs it was asked to end; rows is what it found of each
	// run's row then.
	asked []string
	rows  func(workflowID string) int
	gone  []string
	// terminated are the runs it was asked to terminate, failing with
	// terminateErr.
	terminated   []string
	terminateErr error
}

func (r *purgedRuns) TerminateForDelete(_ context.Context, workflowID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.terminated = append(r.terminated, workflowID)
	return r.terminateErr
}

func (r *purgedRuns) EndForDelete(_ context.Context, _, workflowID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, workflowID)
	if r.rows(workflowID) == 0 {
		r.gone = append(r.gone, workflowID)
	}
	return r.fail[workflowID] == nil, r.fail[workflowID]
}

// purgeRunsFixture is a due project with a run in each state in its chat.
func purgeRunsFixture(t *testing.T) (*deleteFixture, *purgedRuns) {
	t.Helper()
	f := newDeleteFixture(t)
	for _, w := range []struct {
		name          string
		state, reason int
		parent        *string
	}{
		{name: "pending", state: 1},
		{name: "active", state: 2},
		{name: "paused", state: 3, reason: 3},
		{name: "completed", state: 3, reason: 1},
		{name: "failed", state: 3, reason: 2},
		{name: "cancelled", state: 3, reason: 4},
		{name: "sub-agent", state: 2, parent: new(f.chat + "-active")},
	} {
		_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO workflows (id, parent_id, chat_id, workflow_name, thread, created_at, state, stop_reason)
			VALUES (?0, ?1, ?2, 'agent', ?0, ?3, ?4, ?5)`, f.chat+"-"+w.name, w.parent, f.chat, deleteClock, w.state, w.reason).Exec(f.ctx)
		require.NoError(t, err)
	}
	_, err := f.purges.ScheduleProjectDeletion(f.ctx, f.project, f.owner, deleteClock, f.decided())
	require.NoError(t, err)
	runs := &purgedRuns{fail: map[string]error{}, rows: func(id string) int {
		var n int
		if err := f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM workflows WHERE id = ?`, id).Scan(f.ctx, &n); err != nil {
			t.Errorf("read run %s: %v", id, err)
		}
		return n
	}}
	f.purges = projectpurge.New(projectpurge.Deps{DB: f.repo.ORM(), Runs: runs})
	return f, runs
}

func (f *deleteFixture) open() []string {
	return []string{f.chat + "-active", f.chat + "-paused", f.chat + "-pending"}
}

func (f *deleteFixture) exists(t *testing.T) bool {
	t.Helper()
	var n int
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM projects WHERE id = ?`, f.project).Scan(f.ctx, &n))
	return n == 1
}

// A purge ends the runs still open in the project, waiting and paused ones
// too, while their rows are still there. A sub-agent ends with its chat's run.
func TestProjectPurgeEndsOpenRunsBeforeTheirRowsGo(t *testing.T) {
	f, runs := purgeRunsFixture(t)

	res, err := f.purges.PurgeDueProjects(f.ctx, deleteClock.Add(time.Minute), projectpurge.Lease, 50)

	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged)
	assert.False(t, f.exists(t))
	slices.Sort(runs.asked)
	assert.Equal(t, f.open(), runs.asked)
	assert.Empty(t, runs.gone, "each run had its row when it was ended")
}

// A project with a run that cannot be ended keeps everything until the next
// pass. The project after it is purged all the same.
func TestProjectPurgeKeepsAProjectWhoseRunCannotBeEnded(t *testing.T) {
	f, runs := purgeRunsFixture(t)
	runs.fail[f.chat+"-paused"] = errors.New("test: Temporal is unavailable")
	other := "after-" + f.project
	require.NoError(t, store.InsertProject(f.ctx, f.repo.ORM(), &Project{ID: other, UserID: f.owner, Name: "other", Path: "/home/me/" + other,
		CreatedAt: deleteClock, UpdatedAt: deleteClock, LastActive: deleteClock}))
	_, err := f.purges.ScheduleProjectDeletion(f.ctx, other, f.owner, deleteClock.Add(time.Second), f.decided())
	require.NoError(t, err)

	res, err := f.purges.PurgeDueProjects(f.ctx, deleteClock.Add(time.Minute), projectpurge.Lease, 50)

	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged, "the other project")
	assert.Equal(t, 1, res.Failed)
	assert.True(t, f.exists(t))
	_, err = store.GetChat(f.ctx, f.repo.ORM(), f.chat)
	require.NoError(t, err, "its chat is untouched")
	slices.Sort(runs.asked)
	assert.Equal(t, f.open(), runs.asked, "one run that cannot be ended does not keep the others open")

	delete(runs.fail, f.chat+"-paused")
	res, err = f.purges.PurgeDueProjects(f.ctx, deleteClock.Add(16*time.Minute), projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged, "the next pass purges it, without waiting for the lease")
	assert.False(t, f.exists(t))
}

// An immediate purge that cannot end a run reports it and leaves the project,
// hidden, to the worker's next pass.
func TestAnImmediatePurgeThatCannotEndARunIsFinishedByTheWorker(t *testing.T) {
	f, runs := purgeRunsFixture(t)
	runs.fail[f.chat+"-active"] = errors.New("test: Temporal is unavailable")
	claim, err := f.purges.ClaimProjectPurgeNow(f.ctx, f.project, f.decided())
	require.NoError(t, err)

	_, err = f.purges.PurgeClaimedProject(f.ctx, claim)

	require.ErrorContains(t, err, "Temporal is unavailable")
	assert.True(t, f.exists(t))
	projects, _ := f.listed(t)
	assert.False(t, projects)

	delete(runs.fail, f.chat+"-active")
	res, err := f.purges.PurgeDueProjects(f.ctx, time.Now().Add(time.Minute), projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged)
	assert.False(t, f.exists(t))
}

// A run still executing its finally handler keeps its project for a day past
// the deletion date. After that it is terminated and the project goes.
func TestProjectPurgeTerminatesARunStillEndingAfterADay(t *testing.T) {
	f, runs := purgeRunsFixture(t)
	hung := f.chat + "-active"
	runs.fail[hung] = fmt.Errorf("run %s: %w", hung, core.ErrRunStillEnding)

	res, err := f.purges.PurgeDueProjects(f.ctx, deleteClock.Add(projectpurge.EndGrace-time.Minute), projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Failed)
	assert.True(t, f.exists(t))
	assert.Empty(t, runs.terminated)

	late := deleteClock.Add(projectpurge.EndGrace + time.Minute)
	runs.terminateErr = errors.New("test: Temporal is unavailable")
	res, err = f.purges.PurgeDueProjects(f.ctx, late, projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Failed)
	assert.True(t, f.exists(t), "a run that could not be terminated keeps the project")
	assert.Equal(t, []string{hung}, runs.terminated, "only the run still ending")

	runs.terminateErr = nil
	res, err = f.purges.PurgeDueProjects(f.ctx, late.Add(15*time.Minute), projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged)
	assert.False(t, f.exists(t))
}

// While Temporal cannot be reached the project stays, however late it is.
func TestProjectPurgeKeepsAProjectWhileTemporalIsUnavailable(t *testing.T) {
	f, runs := purgeRunsFixture(t)
	runs.fail[f.chat+"-active"] = errors.New("test: Temporal is unavailable")

	res, err := f.purges.PurgeDueProjects(f.ctx, deleteClock.Add(30*24*time.Hour), projectpurge.Lease, 50)

	require.NoError(t, err)
	assert.Equal(t, 1, res.Failed)
	assert.True(t, f.exists(t))
	assert.Empty(t, runs.terminated)
}

// The day counts from an immediate deletion too.
func TestAnImmediatePurgeTerminatesARunStillEndingAfterADay(t *testing.T) {
	f, runs := purgeRunsFixture(t)
	_, err := f.purges.RestoreProject(f.ctx, f.project, f.decided())
	require.NoError(t, err)
	hung := f.chat + "-active"
	runs.fail[hung] = fmt.Errorf("run %s: %w", hung, core.ErrRunStillEnding)
	claim, err := f.purges.ClaimProjectPurgeNow(f.ctx, f.project, f.decided())
	require.NoError(t, err)

	_, err = f.purges.PurgeClaimedProject(f.ctx, claim)
	require.ErrorIs(t, err, core.ErrRunStillEnding)
	assert.True(t, f.exists(t))
	assert.Empty(t, runs.terminated)

	res, err := f.purges.PurgeDueProjects(f.ctx, claim.At.Add(projectpurge.EndGrace+time.Minute), projectpurge.Lease, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Purged)
	assert.False(t, f.exists(t))
	assert.Equal(t, []string{hung}, runs.terminated)
}
