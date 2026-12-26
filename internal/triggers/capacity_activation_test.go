package triggers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// An activation's overrides replace the workflow's caps field by field; key,
// waiting, priority and cancel_running stay the workflow's.
func TestActivationPolicyOverridesOnlyTheCaps(t *testing.T) {
	ctx := context.Background()
	workflow := &reliantv1.WorkflowConcurrency{
		MaxRunning: 12, MaxRunningPerKey: 1, PerMember: 3, Key: "{{ trigger.payload.pr }}",
		Waiting: reliantv1.WorkflowConcurrencyWaiting_WORKFLOW_CONCURRENCY_WAITING_LATEST, Priority: "1",
	}
	none := &core.Trigger{ID: "t"}
	assert.Same(t, workflow, activationPolicy(ctx, none, workflow), "no override: the workflow's policy itself")
	assert.Nil(t, activationPolicy(ctx, none, nil))

	got := activationPolicy(ctx, &core.Trigger{ID: "t", Concurrency: core.TriggerConcurrency{MaxRunning: 4}}, workflow)
	want := proto.Clone(workflow).(*reliantv1.WorkflowConcurrency)
	want.MaxRunning = 4
	assert.True(t, proto.Equal(want, got), "got %v", got)
	assert.Equal(t, uint32(12), workflow.GetMaxRunning(), "the workflow's policy is not modified")

	got = activationPolicy(ctx, &core.Trigger{ID: "t", Concurrency: core.TriggerConcurrency{MaxRunningPerKey: 2, PerMember: 1}}, workflow)
	assert.Equal(t, uint32(12), got.GetMaxRunning())
	assert.Equal(t, uint32(2), got.GetMaxRunningPerKey())
	assert.Equal(t, uint32(1), got.GetPerMember())

	// A workflow with no block is capped by an activation's max_running.
	got = activationPolicy(ctx, &core.Trigger{ID: "t", Concurrency: core.TriggerConcurrency{MaxRunning: 2}}, nil)
	assert.True(t, proto.Equal(&reliantv1.WorkflowConcurrency{MaxRunning: 2}, got), "got %v", got)

	// max_running_per_key needs the workflow's key ...
	got = activationPolicy(ctx, &core.Trigger{ID: "t", Concurrency: core.TriggerConcurrency{MaxRunningPerKey: 2}}, &reliantv1.WorkflowConcurrency{MaxRunning: 5})
	assert.Zero(t, got.GetMaxRunningPerKey(), "no key: nothing to cap per key")
	// ... and, under cancel_running, must be exactly 1.
	cancels := proto.Clone(workflow).(*reliantv1.WorkflowConcurrency)
	cancels.CancelRunning = reliantv1.WorkflowConcurrencyCancelRunning_WORKFLOW_CONCURRENCY_CANCEL_RUNNING_ON_NEW_HEAD
	got = activationPolicy(ctx, &core.Trigger{ID: "t", Concurrency: core.TriggerConcurrency{MaxRunningPerKey: 3}}, cancels)
	assert.Equal(t, uint32(1), got.GetMaxRunningPerKey(), "cancel_running keeps the workflow's 1")
}

// The write semantics of TriggerConcurrency: unset keeps, 0 clears, above 0
// sets; EnableWorkflow's per-trigger override wins field by field.
func TestApplyAndMergeConcurrency(t *testing.T) {
	stored := core.TriggerConcurrency{MaxRunning: 4, PerMember: 2}
	got, err := ApplyConcurrency(stored, nil)
	require.NoError(t, err)
	assert.Equal(t, stored, got, "absent keeps everything")

	got, err = ApplyConcurrency(stored, &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(0), MaxRunningPerKey: proto.Uint32(1)})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerConcurrency{MaxRunningPerKey: 1, PerMember: 2}, got)

	_, err = ApplyConcurrency(stored, &reliantv1.TriggerConcurrency{PerMember: proto.Uint32(MaxConcurrencyOverride + 1)})
	require.Error(t, err)

	assert.Nil(t, ConcurrencyToProto(core.TriggerConcurrency{}))
	wire := ConcurrencyToProto(stored)
	assert.Equal(t, uint32(4), wire.GetMaxRunning())
	assert.Nil(t, wire.MaxRunningPerKey, "a cap not overridden is unset on the wire")

	shared := &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(12), PerMember: proto.Uint32(2)}
	merged := MergeConcurrency(shared, &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(4)})
	assert.Equal(t, uint32(4), merged.GetMaxRunning())
	assert.Equal(t, uint32(2), merged.GetPerMember())
	assert.Equal(t, uint32(12), shared.GetMaxRunning(), "the shared caps are not modified")
	assert.Same(t, shared, MergeConcurrency(shared, nil))
}

// activationTrigger adds a second activation of the fixture's workflow, in
// its project and on its machine, with concurrency overrides c.
func activationTrigger(t *testing.T, f *fireFixture, c core.TriggerConcurrency) *core.Trigger {
	t.Helper()
	other := *f.trigger
	other.ID = uuid.NewString()
	other.Name = "pr-forge"
	other.Concurrency = c
	require.NoError(t, triggertest.Create(context.Background(), f.repo, &other))
	return &other
}

func fireOf(tr *core.Trigger, day int) FireRequest {
	return FireRequest{
		TriggerID:      tr.ID,
		FireWorkflowID: FireWorkflowID(tr.ID) + "-2026-01-0" + string(rune('0'+day)) + "T09:00:00Z",
		ScheduledAt:    time.Date(2026, 1, day, 9, 0, 0, 0, time.UTC),
	}
}

func eventOfFire(t *testing.T, f *fireFixture, req FireRequest) *core.TriggerEvent {
	t.Helper()
	ev, err := rowreads.Of(f.repo).GetTriggerEventByDedupe(context.Background(), core.TriggerEventKindSchedule, req.FireWorkflowID)
	require.NoError(t, err)
	return ev
}

// Two activations of one workflow (max_running: 2): one caps itself at 1,
// the other overrides nothing. Each counts only in its own pool: the capped
// one's second firing waits while the other still launches up to the
// workflow's cap, and its running run takes none of that cap.
func TestActivationConcurrencyHasItsOwnPool(t *testing.T) {
	f, _, _ := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{MaxRunning: 2})
	ctx := context.Background()
	capped := activationTrigger(t, f, core.TriggerConcurrency{MaxRunning: 1})

	out, err := f.firer.Fire(ctx, fireOf(capped, 2))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	out, err = f.firer.Fire(ctx, fireOf(capped, 3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), out.Outcome, "the activation's own cap of 1 holds its second firing")

	for _, day := range []int{2, 3} {
		out, err := f.firer.Fire(ctx, f.fireAt(day))
		require.NoError(t, err)
		require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, "day %d: the capped activation's run takes none of the workflow's cap", day)
	}
	out, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), out.Outcome, "the shared pool still holds the workflow's max_running")

	sharedRef := *f.eventOf(t, 2).CapacityWorkflowRef
	require.Equal(t, store.ActivationCapacityPool(sharedRef, capped.ID), *eventOfFire(t, f, fireOf(capped, 2)).CapacityWorkflowRef)
}

// Setting an override moves the activation's waiting firings into its new
// pool, in order, instead of skipping them; its run already going stays
// counted in the shared pool, so the new pool admits up to its own cap.
func TestActivationConcurrencyToggleRescopesWaitingFirings(t *testing.T) {
	f, _, _ := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{MaxRunning: 1})
	ctx := context.Background()

	out, err := f.firer.Fire(ctx, f.fireAt(2))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	for _, day := range []int{3, 4, 5} {
		out, err := f.firer.Fire(ctx, f.fireAt(day))
		require.NoError(t, err)
		require.Equal(t, string(core.TriggerEventPending), out.Outcome)
	}
	sharedRef := *f.eventOf(t, 3).CapacityWorkflowRef

	edited := *f.trigger
	edited.Concurrency = core.TriggerConcurrency{MaxRunning: 2}
	require.NoError(t, triggertest.Update(ctx, f.repo, &edited))

	out, err = f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, "the firing fires on from the new pool")
	own := store.ActivationCapacityPool(sharedRef, f.trigger.ID)
	for _, day := range []int{4, 5} {
		ev := f.eventOf(t, day)
		require.Equal(t, core.TriggerEventPending, ev.Outcome, "day %d still waits: a toggle never skips a queued firing", day)
		require.Equal(t, own, *ev.CapacityWorkflowRef, "day %d moved to the activation's pool", day)
	}
	require.Equal(t, sharedRef, *f.eventOf(t, 2).CapacityWorkflowRef, "the running run stays counted where it launched")

	out, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, "the new pool's cap is 2")
	out, err = f.firer.Fire(ctx, f.fireAt(5))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), out.Outcome)

	// Clearing the override moves the rest back to the shared pool.
	edited.Concurrency = core.TriggerConcurrency{}
	require.NoError(t, triggertest.Update(ctx, f.repo, &edited))
	out, err = f.firer.Fire(ctx, f.fireAt(5))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), out.Outcome, "the shared pool is full (day 2 still runs)")
	ev := f.eventOf(t, 5)
	require.Equal(t, core.TriggerEventPending, ev.Outcome)
	require.Equal(t, sharedRef, *ev.CapacityWorkflowRef)
}
