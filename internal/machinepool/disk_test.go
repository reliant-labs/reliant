// Copyright (c) 2026 Reliant Labs
package machinepool

import (
	"context"
	"strings"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
)

const gib = uint64(1) << 30

func needs(minFree, perRun uint64) DiskNeed {
	return DiskNeed{MinFreeBytes: minFree * gib, PerRunBytes: perRun * gib}
}

func withFree(m Member, free uint64) Member {
	m.Disk = MemberDisk{Known: true, FreeBytes: free * gib, TotalBytes: 878 * gib}
	return m
}

func diskRow(t *testing.T, freeGiB uint64, at time.Time) core.MachineDiskRow {
	t.Helper()
	stored, err := diskwatch.Encode(diskwatch.Stamp(&reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
		{Label: "temp", TotalBytes: 8 * gib, FreeBytes: gib},
		{Label: "home", TotalBytes: 878 * gib, FreeBytes: freeGiB * gib},
	}}, nil, at))
	if err != nil {
		t.Fatal(err)
	}
	return core.MachineDiskRow{StorageState: stored}
}

// The home volume's report decides, for DiskReportMaxAge; past that, with no
// report, or with one that does not decode, the disk is unknown.
func TestMemberDisk_StaleOrMissingIsUnknown(t *testing.T) {
	now := t0
	fresh := diskRow(t, 85, now.Add(-DiskReportMaxAge))
	fresh.ReservedBytes = 20 * gib
	if d := memberDisk(fresh, now); !d.Known || d.FreeBytes != 85*gib || d.headroom() != 65*gib {
		t.Fatalf("a report %s old = %+v, want 85 GiB free, 65 left", DiskReportMaxAge, d)
	}
	for name, row := range map[string]core.MachineDiskRow{
		"stale":        diskRow(t, 85, now.Add(-DiskReportMaxAge-time.Second)),
		"never":        {},
		"not a report": {StorageState: `{"free_bytes": 1}`},
	} {
		d := memberDisk(row, now)
		if d.Known {
			t.Errorf("%s: %+v, want unknown", name, d)
		}
		m := member("a", PhaseConnected, 0)
		m.Disk = d
		if got := DecideTurn(pool(8), []Member{m}, Turn{Disk: needs(100, 0)}); got.Kind != Run {
			t.Errorf("%s: %v, want run: unknown is not full", name, got.Kind)
		}
	}
}

func TestDecideTurn_Disk(t *testing.T) {
	low, room := withFree(member("low", PhaseConnected, 0), 85), withFree(member("room", PhaseConnected, 3), 207)
	if d := DecideTurn(pool(8), []Member{low, room}, Turn{Disk: needs(100, 10)}); d.Kind != Run || d.Member.Name != "room" {
		t.Fatalf("got %v on %q, want run on room", d.Kind, d.Member.Name)
	}
	if d := DecideTurn(pool(8), []Member{low, room}, Turn{Disk: needs(0, 10)}); d.Kind != Run || d.Member.Name != "low" {
		t.Fatalf("got %v on %q, want run on low: disk_per_run alone asks for no free disk", d.Kind, d.Member.Name)
	}
	// A suspended member known to be full is not woken for nothing; one whose
	// disk is unknown is.
	asleep := member("asleep", PhaseSuspended, 0)
	if d := DecideTurn(pool(8), []Member{low, withFree(asleep, 10)}, Turn{Disk: needs(100, 0)}); d.Kind != Queue {
		t.Fatalf("got %v, want queue", d.Kind)
	}
	if d := DecideTurn(pool(8), []Member{low, asleep}, Turn{Disk: needs(100, 0)}); d.Kind != Wake {
		t.Fatalf("got %v, want wake", d.Kind)
	}
	// Larger than every member's whole disk: never, unless one is unknown.
	if d := DecideTurn(pool(8), []Member{low, room}, Turn{Disk: needs(2000, 0)}); d.Kind != Never || !strings.Contains(d.Reason("cicd"), "low: its whole disk is 878 GiB") {
		t.Fatalf("got %v %q, want never, naming the members' disks", d.Kind, d.Reason("cicd"))
	}
	if d := DecideTurn(pool(8), []Member{low, member("new", PhaseDisconnected, 0)}, Turn{Disk: needs(2000, 0)}); d.Kind != Queue {
		t.Fatalf("got %v, want queue: the unknown member might be large enough", d.Kind)
	}
}

// The restart and disk rules hold together: the member with the room is
// draining and the one that serves lacks it, so the run waits, each member
// saying its own reason, and the draining member's room is owed to nobody.
func TestDecideTurn_DiskAndRestarting(t *testing.T) {
	draining := withFree(member("draining", PhaseConnected, 0), 400)
	draining.Restarting = true
	low := withFree(member("low", PhaseConnected, 0), 85)
	members, turn := []Member{draining, low}, Turn{Disk: needs(100, 10)}
	d := DecideTurn(pool(8), members, turn)
	if d.Kind != Queue {
		t.Fatalf("got %v on %q, want queue", d.Kind, d.Member.Name)
	}
	for _, want := range []string{"draining: " + ReasonRestarting, "low: " + ReasonDisk} {
		if reason := d.Reason("cicd"); !strings.Contains(reason, want) {
			t.Errorf("reason %q does not say %q", reason, want)
		}
	}
	if Admits(pool(8), members, turn) {
		t.Error("the queue counts a restarting member's room as free")
	}
	members[0].Restarting = false
	if d := DecideTurn(pool(8), members, turn); d.Kind != Run || d.Member.Name != "draining" {
		t.Fatalf("got %v on %q, want run on the member with the room, serving again", d.Kind, d.Member.Name)
	}
}

// A run waiting for disk is owed no slot it cannot use, so it holds nobody
// back; one ahead that can use the last slot does, and the disk it will write
// is counted too.
func TestAdmits_Disk(t *testing.T) {
	ahead := func(need DiskNeed) []Waiter {
		w := waiter("event:ahead", 0, 1, t0)
		w.Disk = need
		return []Waiter{w}
	}
	oneSlot := []Member{withFree(member("a", PhaseConnected, 7), 60)}
	if !Admits(pool(8), oneSlot, Turn{Disk: needs(30, 10), Ahead: ahead(needs(100, 10))}) {
		t.Fatal("a run that needs 100 GiB holds back one that needs 30 on a member with 60")
	}
	if !Admits(pool(8), oneSlot, Turn{Ahead: ahead(needs(100, 10))}) {
		t.Fatal("a run waiting for disk holds back one that asks for none")
	}
	if Admits(pool(8), oneSlot, Turn{Disk: needs(30, 10), Ahead: ahead(needs(50, 10))}) {
		t.Fatal("the run ahead can use the last slot, and is owed it")
	}
	manySlots := []Member{withFree(member("a", PhaseConnected, 0), 105)}
	if Admits(pool(8), manySlots, Turn{Disk: needs(100, 10), Ahead: ahead(needs(100, 10))}) {
		t.Fatal("the run ahead leaves 95 GiB, under what this one needs")
	}
	// The run ahead takes the tighter member, leaving the roomy one.
	two := []Member{withFree(member("roomy", PhaseConnected, 7), 200), withFree(member("tight", PhaseConnected, 7), 60)}
	if !Admits(pool(8), two, Turn{Disk: needs(100, 10), Ahead: ahead(needs(30, 10))}) {
		t.Fatal("the run ahead fits on tight, so roomy is free for this one")
	}
}

// A run admitted behind one that needs the roomy member is given the other,
// however much busier it is, and the guard holds it to that: the roomy one is
// the only member the run ahead can use.
func TestDecideTurn_LeavesTheMemberARunAheadNeeds(t *testing.T) {
	big := waiter("event:big", 0, 1, t0)
	big.Disk = needs(100, 10)
	roomy, tight := withFree(member("roomy", PhaseConnected, 0), 100), withFree(member("tight", PhaseConnected, 0), 60)
	tight.LiveRuns = 5 // busy with other work: roomy is the least loaded
	turn := Turn{Disk: needs(30, 10), Ahead: []Waiter{big}}
	if d := DecideTurn(pool(1), []Member{roomy, tight}, turn); d.Kind != Run || d.Member.Name != "tight" {
		t.Fatalf("got %v on %q, want run on tight: roomy is owed to the run ahead", d.Kind, d.Member.Name)
	}
	if d := DecideTurn(pool(1), []Member{roomy, tight}, Turn{Disk: needs(30, 10)}); d.Member.Name != "roomy" {
		t.Fatalf("got %q with nobody ahead, want roomy, the least loaded", d.Member.Name)
	}
	// A run that asks for no disk leaves it too.
	if d := DecideTurn(pool(1), []Member{roomy, tight}, Turn{Ahead: []Waiter{big}}); d.Kind != Run || d.Member.Name != "tight" {
		t.Fatalf("got %v on %q, want run on tight", d.Kind, d.Member.Name)
	}

	s := newFakeRunStore(memberRow("roomy", "connected", 0), memberRow("tight", "connected", 0))
	s.pools["cicd"].MaxRunsPerMember = 1
	s.disks = map[string]core.MachineDiskRow{"id-roomy": diskRow(t, 100, t0), "id-tight": diskRow(t, 60, t0)}
	q := &fakeQueue{}
	p := NewPlacer(s).WithQueue(q).WithClock(func() time.Time { return t0 })
	pl := PoolFromCore(s.pools["cicd"])
	ahead, me := EventAsk("big", 0), EventAsk("me", 0)
	ahead.Disk, me.Disk = needs(100, 10), needs(30, 10)
	for _, ask := range []Ask{ahead, me} {
		if err := p.Enroll(context.Background(), pl, "proj", ask); err != nil {
			t.Fatal(err)
		}
	}
	for daemonID, want := range map[string]string{"id-roomy": MemberBusy, "id-tight": ""} {
		if reason, err := p.SlotGuardFor(pl, Member{DaemonID: daemonID}, "proj", me)(context.Background()); err != nil || reason != want {
			t.Fatalf("guard on %s = %q %v, want %q", daemonID, reason, err, want)
		}
	}
}

func diskRunStore(t *testing.T, free map[string]uint64) *fakeRunStore {
	t.Helper()
	s := newFakeRunStore(memberRow("low", "connected", 0), memberRow("room", "connected", 1))
	s.pools["cicd"].MaxRunsPerMember = 8
	s.disks = map[string]core.MachineDiskRow{}
	for name, gb := range free {
		s.disks["id-"+name] = diskRow(t, gb, t0)
	}
	return s
}

func diskRequest(workflowID string, need DiskNeed) RunRequest {
	r := poolRequest("")
	r.WorkflowID, r.ChatID, r.Disk = workflowID, "chat-"+workflowID, need
	return r
}

// A workflow's own placement (daemon: {pool: …}) asks the same way, records
// what the run keeps, and reads no disk for a run that asks for none.
func TestPlaceRun_Disk(t *testing.T) {
	ctx := context.Background()
	s := diskRunStore(t, map[string]uint64{"low": 85, "room": 115})
	q := &fakeQueue{}
	p := NewRunPlacer(s, s, s).WithQueue(q).WithClock(func() time.Time { return t0 })
	for _, wf := range []string{"wf-1", "wf-2"} {
		if out, err := p.PlaceRun(ctx, diskRequest(wf, needs(100, 10))); err != nil || out.DaemonID != "id-room" {
			t.Fatalf("%s: %+v %v, want id-room", wf, out, err)
		}
	}
	out, err := p.PlaceRun(ctx, diskRequest("wf-3", needs(100, 10)))
	if err != nil || !out.Waiting || !strings.Contains(out.Reason, "room: not enough disk (115 GiB free, 20 GiB of it kept") || !q.has(RunWaiterKey("wf-3", "")) {
		t.Fatalf("%+v %v; want a wait naming the 20 GiB kept, in the queue", out, err)
	}
	if out, err := p.PlaceRun(ctx, diskRequest("wf-big", needs(2000, 0))); err != nil || !out.Exhausted || out.Waiting {
		t.Fatalf("%+v %v; want exhausted: no wait can help", out, err)
	}

	s = diskRunStore(t, map[string]uint64{"low": 1, "room": 1})
	if out, err := NewRunPlacer(s, s, s).PlaceRun(ctx, diskRequest("wf-1", DiskNeed{})); err != nil || out.DaemonID != "id-low" || s.diskReads+s.diskLocks != 0 {
		t.Fatalf("%+v %v after %d disk reads and %d locks; want id-low, least loaded, and neither", out, err, s.diskReads, s.diskLocks)
	}
}

// Two launches that chose the same member do not both count on its last room:
// the guard reads the disk again under the pool's lock.
func TestSlotGuardFor_DiskUnderTheLock(t *testing.T) {
	ctx := context.Background()
	s := diskRunStore(t, map[string]uint64{"room": 105})
	p := NewPlacer(s).WithClock(func() time.Time { return t0 })
	ask := EventAsk("me", 0)
	ask.Disk = needs(100, 10)
	for _, maxPer := range []int{8, 0} {
		s.placed = map[string]*core.RunMachinePlacement{}
		guard := p.SlotGuardFor(pool(maxPer), Member{DaemonID: "id-room"}, "proj", ask)
		if reason, err := guard(ctx); err != nil || reason != "" {
			t.Fatalf("max %d: %q %v, want to proceed", maxPer, reason, err)
		}
		s.placed["other/"] = &core.RunMachinePlacement{DaemonID: "id-room", DiskPerRunBytes: 10 * gib}
		if reason, err := guard(ctx); err != nil || reason != MemberBusy {
			t.Fatalf("max %d: %q %v, want %q once another run took the room", maxPer, reason, err, MemberBusy)
		}
	}
}

// What the launching firing resolved wins over the runtime's literals.
func TestPlaceRunActivity_Disk(t *testing.T) {
	s := diskRunStore(t, map[string]uint64{"low": 60, "room": 60})
	q := &fakeQueue{chatDisk: map[string]core.PlacementDisk{"chat-urgent": needs(30, 10)}}
	act := PlaceRunActivity{
		Projects: ownProjects("u"),
		Chats:    fakeChats{"chat-1": {ID: "chat-1", UserID: "u", ProjectID: "proj"}, "chat-urgent": {ID: "chat-urgent", UserID: "u", ProjectID: "proj"}},
		Placer:   NewRunPlacer(s, s, s).WithQueue(q).WithClock(func() time.Time { return t0 }),
	}
	in := PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-1", Pool: "cicd", MinFreeDiskBytes: 100 * gib, DiskPerRunBytes: 10 * gib}
	if out, err := act.Execute(context.Background(), in); err != nil || !out.Waiting {
		t.Fatalf("%+v %v, want a wait for 100 GiB", out, err)
	}
	in.ChatID, in.WorkflowID = "chat-urgent", "wf-2"
	if out, err := act.Execute(context.Background(), in); err != nil || out.DaemonID == "" || s.placed["wf-2/"].DiskPerRunBytes != 10*gib {
		t.Fatalf("%+v %v, want placed at the firing's 30 GiB", out, err)
	}
}
