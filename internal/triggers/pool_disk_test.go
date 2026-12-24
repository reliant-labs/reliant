// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/machinepool"
)

const gib = uint64(1) << 30

// diskPool is a pool of two members, "full" and "roomy", that a pr workflow's
// events are fired onto through EventFirer: its runs ask for 100 GiB free, 30
// for an urgent one, none for a reconcile, and keep 10 GiB each.
type diskPool struct {
	t       *testing.T
	repo    *fakeRepo
	pools   *fakePoolStore
	queue   *fakeWaiters
	placer  *machinepool.Placer
	firer   *EventFirer
	trigger *core.Trigger
	events  map[string]*core.TriggerEvent
	clock   time.Time
}

func newDiskPool(t *testing.T, placement *reliantv1.WorkflowPlacement) *diskPool {
	t.Helper()
	p := &diskPool{t: t, repo: newFakeRepo(), events: map[string]*core.TriggerEvent{}, clock: time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)}
	p.pools = newFakePool(8, "full", "roomy")
	p.pools.repo, p.pools.disks, p.pools.placed = p.repo, map[string]string{}, map[string][]string{}
	p.queue = &fakeWaiters{repo: p.repo, pools: p.pools}
	p.placer = machinepool.NewPlacer(p.pools).WithQueue(p.queue).WithClock(func() time.Time { return p.clock })
	p.trigger = webhookTrigger(t, "")
	p.trigger.DaemonID, p.trigger.MachinePoolID, p.trigger.UserID = "", "pool-cicd", "user-1"
	p.repo.triggers[p.trigger.ID] = p.trigger
	p.firer = NewEventFirer(p.repo, &poolLauncher{store: p.pools}).WithPlacer(p.placer).
		WithWorkflows(capacityResolver{wf: &reliantv1.Workflow{Placement: placement}})
	return p
}

func prPlacement() *reliantv1.WorkflowPlacement {
	return &reliantv1.WorkflowPlacement{
		MinFreeDisk: "'urgent' in trigger.payload.labels ? '30GiB' : 'reconcile' in trigger.payload.labels ? '0' : '100GiB'",
		DiskPerRun:  "10GiB",
	}
}

// report stores member's disk report as the gateway does, made now.
func (p *diskPool) report(member string, freeGiB uint64) {
	p.t.Helper()
	stored, err := diskwatch.Encode(diskwatch.Stamp(&reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
		{Label: "home", TotalBytes: 878 * gib, FreeBytes: freeGiB * gib},
	}}, nil, p.clock))
	require.NoError(p.t, err)
	p.pools.disks["d-"+member] = stored
}

func (p *diskPool) busy(member string, runs int) {
	p.pools.set(member, func(m *core.MachinePoolMemberRow) { m.LiveRuns, m.MachineLiveRuns = runs, runs })
}

// event is the pending event key, recorded the first time it is asked for.
func (p *diskPool) event(key string, labels ...any) *core.TriggerEvent {
	if p.events[key] == nil {
		p.events[key] = pendingEvent(p.repo, p.trigger, key, map[string]any{"labels": append([]any{}, labels...)})
	}
	return p.events[key]
}

// stored is the event key as recorded now.
func (p *diskPool) stored(key string) *core.TriggerEvent {
	p.t.Helper()
	ev, err := p.repo.GetTriggerEventByDedupe(context.Background(), p.event(key).Kind, p.event(key).DedupeKey)
	require.NoError(p.t, err)
	return ev
}

// fire fires the event key (recorded as pending the first time) and returns
// the outcome and the member its run was placed on.
func (p *diskPool) fire(key string, labels ...any) (*FireOutput, string) {
	p.t.Helper()
	ev := p.event(key, labels...)
	out, err := p.firer.Fire(context.Background(), EventFireInput{TriggerID: p.trigger.ID, Kind: ev.Kind, DedupeKey: ev.DedupeKey})
	require.NoError(p.t, err)
	if out.Outcome == string(core.TriggerEventPending) {
		return out, ""
	}
	require.Equal(p.t, string(core.TriggerEventLaunched), out.Outcome, out.Reason)
	for member, keys := range p.pools.placed {
		for _, k := range keys {
			if k == ev.DedupeKey {
				return out, member
			}
		}
	}
	p.t.Fatalf("%s launched on no member", key)
	return nil, ""
}

// The loop of 2026-12-22: ovh-build-1, under its disk floor, refused every pr
// run, so it stayed idle and least-loaded placement kept choosing it over cicd,
// which had room and 3 runs. The run lands on the member with room, every time.
func TestPoolDisk_FullMemberLosesToABusierOneWithRoom(t *testing.T) {
	p := newDiskPool(t, prPlacement())
	p.report("full", 85)
	p.report("roomy", 207)
	p.busy("roomy", 3)
	for _, key := range []string{"pr-1", "pr-2", "pr-3"} {
		if _, member := p.fire(key); member != "d-roomy" {
			t.Fatalf("%s placed on %q, want d-roomy", key, member)
		}
	}

	// The premise: a workflow that asks for no disk still goes to the idle one.
	p = newDiskPool(t, nil)
	p.report("full", 85)
	p.busy("roomy", 3)
	if _, member := p.fire("pr-1"); member != "d-full" {
		t.Fatalf("a run that asks for nothing was placed on %q, want d-full, as before", member)
	}
}

// None has room: the firing waits in the queue, its event says disk is why,
// and it keeps its place across refires. Once a member frees up, the pool wake
// picks it and it lands there.
func TestPoolDisk_WaitsNamingDiskThenTakesTheMemberThatFreesUp(t *testing.T) {
	p := newDiskPool(t, prPlacement())
	p.report("full", 85)
	p.report("roomy", 99)
	ctx := context.Background()
	for range 2 {
		out, _ := p.fire("pr-1")
		require.Equal(t, string(core.TriggerEventPending), out.Outcome)
		want := machinepool.WaitingPrefix + "cicd (full: not enough disk (85 GiB free; the run needs 100 GiB); roomy: not enough disk (99 GiB free; the run needs 100 GiB))"
		require.Equal(t, want, out.Reason)
		require.Equal(t, want, p.stored("pr-1").OutcomeDetail, "the waiting event shows why")
		require.Equal(t, core.TriggerEventPending, p.stored("pr-1").Outcome)
		require.Len(t, p.queue.keys(), 1)
		p.clock = p.clock.Add(time.Minute)
	}
	woken, err := p.placer.WakeablePoolEvents(ctx)
	require.NoError(t, err)
	require.Empty(t, woken, "no member has room: nothing to wake")

	p.report("full", 140)
	woken, err = p.placer.WakeablePoolEvents(ctx)
	require.NoError(t, err)
	require.Len(t, woken, 1)
	if _, member := p.fire("pr-1"); member != "d-full" {
		t.Fatalf("placed on %q, want d-full, which freed up", member)
	}
	require.Empty(t, p.queue.keys())
}

// An urgent run takes a member an ordinary one may not, and is not held back
// by the ordinary one waiting ahead of it; nor is a run that asks for none.
func TestPoolDisk_UrgentAndReconcileAreAdmittedWhereAnOrdinaryRunIsNot(t *testing.T) {
	p := newDiskPool(t, prPlacement())
	p.report("full", 60)
	p.report("roomy", 60)
	out, _ := p.fire("ordinary")
	require.Equal(t, string(core.TriggerEventPending), out.Outcome)
	p.clock = p.clock.Add(time.Minute)
	if _, member := p.fire("fix", "urgent"); member == "" {
		t.Fatal("the urgent run (30 GiB) must be placed with 60 GiB free")
	}
	if _, member := p.fire("tick", "reconcile"); member == "" {
		t.Fatal("a run that asks for no free disk must be placed")
	}
	p.report("full", 20)
	p.report("roomy", 20)
	out, _ = p.fire("fix-2", "urgent")
	require.Equal(t, string(core.TriggerEventPending), out.Outcome, "20 GiB is under the urgent floor too")
}

// disk_per_run counts from the launch: the runs placed have written nothing,
// the reports have not moved, and yet the pool stops at the runs that fit.
func TestPoolDisk_PlacedRunsKeepTheirDiskBeforeTheyWriteIt(t *testing.T) {
	p := newDiskPool(t, prPlacement())
	p.report("full", 50)
	p.report("roomy", 130)
	for _, key := range []string{"pr-1", "pr-2", "pr-3", "pr-4"} {
		if _, member := p.fire(key); member != "d-roomy" {
			t.Fatalf("%s placed on %q, want d-roomy", key, member)
		}
	}
	out, _ := p.fire("pr-5")
	require.Equal(t, string(core.TriggerEventPending), out.Outcome)
	require.Contains(t, out.Reason, "roomy: not enough disk (130 GiB free, 40 GiB of it kept for runs already here; the run needs 100 GiB)")

	p.pools.placed["d-roomy"] = p.pools.placed["d-roomy"][1:] // pr-1 ends
	if _, member := p.fire("pr-5"); member != "d-roomy" {
		t.Fatalf("placed on %q once a run ended, want d-roomy", member)
	}
}

// A need no member's whole disk could meet fails the firing, saying so.
func TestPoolDisk_ImpossibleNeedFailsInsteadOfWaiting(t *testing.T) {
	p := newDiskPool(t, &reliantv1.WorkflowPlacement{MinFreeDisk: "2TiB"})
	p.report("full", 85)
	p.report("roomy", 207)
	ev := p.event("pr-1")
	out, err := p.firer.Fire(context.Background(), EventFireInput{TriggerID: p.trigger.ID, Kind: ev.Kind, DedupeKey: ev.DedupeKey})
	if err == nil {
		require.Equal(t, string(core.TriggerEventFailed), out.Outcome)
	}
	stored := p.stored("pr-1")
	require.Equal(t, core.TriggerEventFailed, stored.Outcome)
	require.Contains(t, stored.OutcomeDetail, "no machine in pool cicd can ever run this")
	require.Contains(t, stored.OutcomeDetail, "roomy: its whole disk is 878 GiB")
	require.Empty(t, p.queue.keys())
}
