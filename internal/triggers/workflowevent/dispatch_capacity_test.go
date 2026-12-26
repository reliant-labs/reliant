// Copyright (c) 2025 Reliant Labs
package workflowevent

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/lineage"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// limited is a fixture whose trigger launches a workflow declaring
// concurrency, dispatched and fired as the worker wires them
// (workersetup.RegisterAll).
func limited(t *testing.T, concurrency string) (*fixture, *triggers.EventFirer, *core.Trigger) {
	t.Helper()
	f := newFixture(t)
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, f.repo).CreateWorkflowDraft(context.Background(), &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: f.userID, Name: "train", Slug: "train",
		Definition: "name: train\nconcurrency: " + concurrency + "\nentry: [echo]\nnodes:\n  - id: echo\n    type: run\n    command: \"echo hi\"\n",
		Status:     db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1,
	}))
	tr := f.addTrigger(f.userID, f.projectID, "lane-done", "train", Source{Workflows: []string{"code-review"}, Outcomes: []string{"finished"}})
	workflows := pinnedWorkflows(t, f.repo)
	firer := triggers.NewEventFirer(triggers.NewStores(f.repo), f.launcher).WithWorkflows(workflows).WithCapacityDescriptions(f.starter)
	f.dispatcher.WithWorkflows(workflows).WithFirer(firer)
	return f, firer, tr
}

func (f *fixture) firing(tr *core.Trigger, ev *core.RunEvent) *core.TriggerEvent {
	f.t.Helper()
	row, err := rowreads.Of(f.repo).GetTriggerEventByDedupe(context.Background(), runevents.TriggerEventKind, dedupeKey(tr.ID, ev.ID))
	require.NoError(f.t, err)
	return row
}

// A run started by another run's outcome counts against its workflow's
// concurrency limit and waits its turn, like every other trigger kind's. It
// was launched at once whatever the limit: 0 of 1,628 such firings waited in
// 48 h, and a workflow limited to 4 runs had up to 15 (2026-12-24).
func TestDispatch_ALimitedWorkflowsFiringWaitsForASlot(t *testing.T) {
	f, firer, tr := limited(t, "{max_running: 1, waiting: latest, key: '{{ trigger.payload.trigger_name }}'}")
	ctx := context.Background()
	var evs []*core.RunEvent
	var results []Result
	for range 3 {
		ev := f.finish(f.humanRun("code-review"), core.RunEventFinished)
		res, err := f.dispatcher.Dispatch(ctx, ev)
		require.NoError(t, err)
		evs, results = append(evs, ev), append(results, resultFor(t, res, tr.ID))
	}
	require.Equal(t, core.TriggerEventLaunched, results[0].Outcome)
	assert.Equal(t, core.TriggerEventPending, results[1].Outcome)
	assert.Equal(t, core.TriggerEventPending, results[2].Outcome)
	assert.Equal(t, 1, f.starter.count(), "the limit is 1")
	superseded := f.firing(tr, evs[1])
	assert.Equal(t, core.TriggerEventSkipped, superseded.Outcome, "waiting: latest keeps the newest waiting firing")
	assert.Equal(t, store.TriggerCapacitySuperseded, superseded.OutcomeDetail)

	// A retried dispatch reports each firing's record and starts nothing.
	for i, want := range []core.TriggerEventOutcome{core.TriggerEventLaunched, core.TriggerEventSkipped, core.TriggerEventPending} {
		res, err := f.dispatcher.Dispatch(ctx, evs[i])
		require.NoError(t, err)
		assert.Equal(t, want, resultFor(t, res, tr.ID).Outcome)
	}
	assert.Equal(t, 1, f.starter.count())

	// The slot frees: the waiting one launches as the run its dispatch
	// would have started.
	f.starter.complete(results[0].ChatID)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET capacity_start_attempt_at=now()-interval '1 hour' WHERE chat_id=?`, results[0].ChatID).Exec(ctx)
	require.NoError(t, err)
	row := f.firing(tr, evs[2])
	out, err := firer.Fire(ctx, triggers.EventFireInput{TriggerID: tr.ID, Kind: row.Kind, DedupeKey: row.DedupeKey})
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	assert.Equal(t, 2, f.starter.count())

	launchedFirst, err := store.GetChat(ctx, f.repo.ORM(), results[0].ChatID)
	require.NoError(t, err)
	launchedLater, err := store.GetChat(ctx, f.repo.ORM(), out.ChatID)
	require.NoError(t, err)
	assert.Equal(t, "lane-done · code-review finished", launchedFirst.Title)
	assert.Equal(t, launchedFirst.Title, launchedLater.Title, "filters read the title: waiting does not change it")
	assert.Equal(t, uuid.NewSHA1(uuid.MustParse("7d0f3a52-91c4-4b0e-a8f6-3c2e5b19d4a7"), []byte(row.DedupeKey)).String(), out.ChatID)
	chain, err := lineage.Of(ctx, f.dispatcher.reads, out.ChatID)
	require.NoError(t, err)
	_, blocked := chain.Blocked(tr.ID)
	assert.True(t, blocked, "the loop guard still sees the chain behind a run that waited")

	res, err := f.dispatcher.Dispatch(ctx, evs[2])
	require.NoError(t, err)
	assert.Equal(t, out.ChatID, launchedChat(t, res, tr.ID))
	assert.Equal(t, 2, f.starter.count(), "a dispatch retried after the launch starts nothing")
}

// A server that cannot count the runs retries, and launches nothing past the
// limit. A workflow without one needs no counting.
func TestDispatch_WithoutAFirerOnlyALimitedWorkflowWaits(t *testing.T) {
	f, _, tr := limited(t, "{max_running: 1}")
	free := f.addTrigger(f.userID, f.projectID, "free", "no-limit", Source{Workflows: []string{"code-review"}, Outcomes: []string{"finished"}})
	f.dispatcher.firer = nil
	ev := f.finish(f.humanRun("code-review"), core.RunEventFinished)

	res, err := f.dispatcher.Dispatch(context.Background(), ev)
	require.ErrorContains(t, err, "concurrency limit")
	require.Len(t, res, 1)
	launchedChat(t, res, free.ID)
	assert.Equal(t, 1, f.starter.count())
	assert.Equal(t, core.TriggerEventPending, f.firing(tr, ev).Outcome)
}
