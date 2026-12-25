// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

var t0 = time.Date(2026, 10, 30, 16, 0, 0, 0, time.UTC)

func member(name string, phase Phase, live int) Member {
	return Member{DaemonID: "id-" + name, Name: name, Phase: phase, LiveRuns: live, PoolRuns: live, Installed: true, Verified: phase == PhaseConnected, CatalogDigest: "cat-main", CatalogChangedAt: t0}
}

func pool(maxPer int) Pool {
	return Pool{ID: "pool-1", Name: "cicd", Selector: DefaultSelector("cicd"), MaxRunsPerMember: maxPer}
}

func TestDecide_LeastLoadedConnectedMember(t *testing.T) {
	d := Decide(pool(3), []Member{member("a", PhaseConnected, 2), member("b", PhaseConnected, 0), member("c", PhaseConnected, 1)})
	if d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("got %v on %q, want run on b (fewest live runs)", d.Kind, d.Member.Name)
	}
}

// Equally loaded members are not chosen by name ("cicd" sorted first and
// won every tie): each run ranks them its own way, so ties spread across
// runs, while the same run, asked again in any member order, gets the same
// member.
func TestDecide_TiesSpreadAcrossRunsNotByName(t *testing.T) {
	ms := []Member{member("c", PhaseConnected, 1), member("a", PhaseConnected, 1), member("b", PhaseConnected, 1)}
	won := map[string]int{}
	for i := 0; i < 300; i++ {
		key := EventWaiterKey(fmt.Sprintf("ev-%d", i))
		first := DecideTurn(pool(0), ms, Turn{Key: key})
		won[first.Member.Name]++
		for j := 0; j < len(ms); j++ {
			ms = append(ms[1:], ms[0])
			if d := DecideTurn(pool(0), ms, Turn{Key: key}); d.Member.Name != first.Member.Name {
				t.Fatalf("run %s: got %q in another member order, want %q", key, d.Member.Name, first.Member.Name)
			}
		}
	}
	for _, name := range []string{"a", "b", "c"} {
		if won[name] < 50 {
			t.Fatalf("ties won = %v: want each of 300 runs' ties spread over every member", won)
		}
	}
}

// Equal loads go first to the member with fewer runs this pool placed.
func TestDecide_EqualLoadPrefersFewerPoolPlacedRuns(t *testing.T) {
	a, b := member("a", PhaseConnected, 2), member("b", PhaseConnected, 2)
	a.PoolRuns, b.PoolRuns = 2, 0
	for i := 0; i < 20; i++ {
		if d := DecideTurn(pool(4), []Member{a, b}, Turn{Key: fmt.Sprintf("k%d", i)}); d.Member.Name != "b" {
			t.Fatalf("got %q, want b (none of its runs are the pool's)", d.Member.Name)
		}
	}
}

// A member's load is every live run on it, however it got there: one busy
// with runs pinned to it by id, or placed by another pool, is not idle.
func TestDecide_CountsRunsThePoolDidNotPlace(t *testing.T) {
	pinned := member("a", PhaseConnected, 5) // 5 runs pinned to a; the pool placed none
	if d := Decide(pool(8), []Member{pinned, member("b", PhaseConnected, 0)}); d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("got %v on %q, want run on idle b", d.Kind, d.Member.Name)
	}
	// Unrelated load informs ranking but never consumes the pool's limit.
	full := member("a", PhaseConnected, 30)
	full.PoolRuns = 0
	d := Decide(pool(3), []Member{full})
	if d.Kind != Run || FreeFor(pool(3), []Member{full}, 0) != 3 {
		t.Fatalf("unrelated runs consumed pool capacity: %+v", d)
	}
}

// A member's share of the run limit is scaled by its CPUs over the pool's
// largest member's (rounded, at least 1), and load is live runs over that
// share: a 16-CPU member beside 48-CPU ones takes a third as many runs.
func TestDecide_ScalesEachMembersCapByItsCPUs(t *testing.T) {
	sized := func(name string, live int, cpus float64) Member {
		m := member(name, PhaseConnected, live)
		m.CPUs = cpus
		return m
	}
	p := pool(8)
	for _, c := range []struct {
		cpus, poolCPUs float64
		limit, want    int
	}{
		{48, 48, 8, 8}, {16, 48, 8, 8}, {16, 48, 1, 1}, {1, 48, 8, 8}, {0, 48, 8, 8}, {16, 0, 8, 8}, {24, 48, 0, 0},
	} {
		m := Member{CPUs: c.cpus, PoolCPUs: c.poolCPUs}
		if got := (Pool{MaxRunsPerMember: c.limit}).MemberCap(m, 0); got != c.want {
			t.Errorf("cap of %v/%v CPUs at limit %d = %d, want %d", c.cpus, c.poolCPUs, c.limit, got, c.want)
		}
	}

	// 3/8 on a large member is more loaded than 1/3 on the small one.
	ms := WithPoolCPUs([]Member{sized("cicd", 4, 48), sized("ovh-build-1", 4, 48), sized("ns5005941", 1, 16)})
	if d := Decide(p, ms); d.Kind != Run || d.Member.Name != "ns5005941" {
		t.Fatalf("got %v on %q, want the small member, proportionally least loaded", d.Kind, d.Member.Name)
	}
	// At its share (3 of 8), the small member is full though the large
	// ones have room.
	ms = WithPoolCPUs([]Member{sized("cicd", 4, 48), sized("ns5005941", 3, 16)})
	d := Decide(p, ms)
	if d.Kind != Run || d.Member.Name != "cicd" {
		t.Fatalf("got %v on %q, want cicd", d.Kind, d.Member.Name)
	}
	if len(d.Skipped) != 0 {
		t.Fatalf("CPU weighting changed capacity: %+v", d.Skipped)
	}
	if got := FreeFor(p, ms, 0); got != 9 {
		t.Fatalf("free slots = %d, want 4 + 5 with uniform limits", got)
	}
}

func TestDecide_FullMembersArePassedOver(t *testing.T) {
	d := Decide(pool(2), []Member{member("a", PhaseConnected, 2), member("b", PhaseConnected, 1)})
	if d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("got %v on %q, want run on b", d.Kind, d.Member.Name)
	}
	if len(d.Skipped) != 1 || d.Skipped[0].Name != "a" || !strings.HasPrefix(d.Skipped[0].Reason, ReasonFull) {
		t.Fatalf("skipped = %+v, want a full", d.Skipped)
	}
}

func TestDecide_PrefersConnectedThenWaitsForStartingThenWakes(t *testing.T) {
	d := Decide(pool(0), []Member{member("a", PhaseSuspended, 0), member("b", PhaseStarting, 0), member("c", PhaseConnected, 5)})
	if d.Kind != Run || d.Member.Name != "c" {
		t.Fatalf("got %v on %q, want run on connected c even though busier", d.Kind, d.Member.Name)
	}
	// A member on its way up is waited for: never pinned to (it may come up
	// with an empty disk), and no second machine is woken beside it.
	d = Decide(pool(0), []Member{member("a", PhaseSuspended, 0), member("b", PhaseStarting, 0)})
	if d.Kind != Queue || !strings.Contains(d.Reason("cicd"), "b: "+ReasonStarting) {
		t.Fatalf("got %v %q, want queue waiting for starting b", d.Kind, d.Reason("cicd"))
	}
	d = Decide(pool(0), []Member{member("a", PhaseSuspended, 0), member("b", PhaseDisconnected, 0)})
	if d.Kind != Wake || d.Member.Name != "a" {
		t.Fatalf("got %v on %q, want wake a", d.Kind, d.Member.Name)
	}
	if r := d.Reason("cicd"); !strings.HasPrefix(r, WaitingPrefix) || !strings.Contains(r, "waking a") {
		t.Fatalf("wake reason %q: a woken member's run waits, saying so", r)
	}
}

// Wake, then place: a member that has just connected takes runs only once its
// checkout was seen on its disk since that connection. An ephemeral member
// wakes with an empty disk while its project still reads as installed; until
// the checkout is back it is waited for, and nothing else is woken.
func TestDecide_ConnectedButUnverifiedIsWaitedFor(t *testing.T) {
	fresh := member("a", PhaseConnected, 0)
	fresh.Verified = false
	d := Decide(pool(0), []Member{fresh, member("b", PhaseSuspended, 0)})
	if d.Kind != Queue || !strings.Contains(d.Reason("cicd"), "a: "+ReasonVerifying) {
		t.Fatalf("got %v %q, want queue waiting for a's checkout, b left asleep", d.Kind, d.Reason("cicd"))
	}
	fresh.Verified = true
	if d := Decide(pool(0), []Member{fresh, member("b", PhaseSuspended, 0)}); d.Kind != Run || d.Member.Name != "a" {
		t.Fatalf("verified: got %v on %q, want run on a", d.Kind, d.Member.Name)
	}
	// A verified member with room is used even while another is verifying.
	busy := member("c", PhaseConnected, 3)
	fresh.Verified = false
	if d := Decide(pool(0), []Member{fresh, busy}); d.Kind != Run || d.Member.Name != "c" {
		t.Fatalf("got %v on %q, want run on verified c", d.Kind, d.Member.Name)
	}
}

func TestDecide_QueuesWhenEveryMemberIsFullOrDown(t *testing.T) {
	d := Decide(pool(1), []Member{member("a", PhaseConnected, 1), member("b", PhaseFailed, 0), member("c", PhaseDisconnected, 0)})
	if d.Kind != Queue {
		t.Fatalf("got %v, want queue", d.Kind)
	}
	reason := d.Reason("cicd")
	for _, want := range []string{"a: full (1/1 runs)", "b: " + ReasonFailed, "c: " + ReasonDisconnected} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q lacks %q", reason, want)
		}
	}
}

// A member draining for a restart refuses a run's first command, so the run
// goes to another member however idle the draining one is; with none, it
// waits, and says why. When the daemon gives the update up and serves again,
// the same member takes the run.
func TestDecide_PassesOverARestartingMember(t *testing.T) {
	draining := member("a", PhaseConnected, 0)
	draining.Restarting = true
	busy := member("b", PhaseConnected, 5)
	if d := Decide(pool(8), []Member{draining, busy}); d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("got %v on %q, want run on b: a is restarting", d.Kind, d.Member.Name)
	}

	other := member("c", PhaseConnected, 0)
	other.Restarting = true
	d := Decide(pool(8), []Member{draining, other})
	if d.Kind != Queue {
		t.Fatalf("got %v on %q, want queue: every member is restarting", d.Kind, d.Member.Name)
	}
	if reason := d.Reason("cicd"); !strings.Contains(reason, "a: "+ReasonRestarting) {
		t.Errorf("reason %q does not say a is restarting", reason)
	}
	if Admits(pool(8), []Member{draining, other}, Turn{}) {
		t.Error("the queue counts a restarting member's slots as free")
	}

	if d := Decide(pool(8), []Member{draining, member("s", PhaseSuspended, 0)}); d.Kind != Wake || d.Member.Name != "s" {
		t.Fatalf("got %v on %q, want wake s rather than wait out a's restart", d.Kind, d.Member.Name)
	}

	draining.Restarting = false // the drain was declined: it serves again
	if d := Decide(pool(8), []Member{draining, other}); d.Kind != Run || d.Member.Name != "a" {
		t.Fatalf("got %v on %q, want run on a, serving again", d.Kind, d.Member.Name)
	}
}

// A chat's own machine is no exception while it restarts.
func TestPreferHeld_NotARestartingMember(t *testing.T) {
	m := member("a", PhaseConnected, 0)
	held := map[string]bool{m.DaemonID: true}
	if _, ok := preferHeld(pool(8), []Member{m}, held, ""); !ok {
		t.Fatal("a held member that can take the run was not preferred")
	}
	m.Restarting = true
	if got, ok := preferHeld(pool(8), []Member{m}, held, ""); ok {
		t.Fatalf("preferred %q, which is restarting", got.Name)
	}
}

func TestDecide_EmptyPoolQueuesAndSaysSo(t *testing.T) {
	d := Decide(pool(0), nil)
	if d.Kind != Queue || !strings.Contains(d.Reason("cicd"), "no members") {
		t.Fatalf("got %v %q", d.Kind, d.Reason("cicd"))
	}
}

// A member whose catalog differs from the pool's is never placed on, even
// when it is the only free one: the run waits (fail closed).
func TestDecide_CatalogDriftFailsClosed(t *testing.T) {
	stale := member("c", PhaseConnected, 0)
	stale.CatalogDigest, stale.CatalogChangedAt = "cat-old", t0.Add(time.Hour) // newest files, not the majority's
	d := Decide(pool(1), []Member{member("a", PhaseConnected, 1), member("b", PhaseConnected, 1), stale})
	if d.Kind != Queue {
		t.Fatalf("got %v on %q, want queue: the only free member has a different catalog", d.Kind, d.Member.Name)
	}
	if d.ExpectedCatalog != "cat-main" {
		t.Fatalf("expected catalog %q, want the majority's", d.ExpectedCatalog)
	}
	if !strings.Contains(d.Reason("cicd"), "c: "+ReasonCatalogDiffers) {
		t.Fatalf("reason %q does not name the drift", d.Reason("cicd"))
	}
}

func TestDecide_NotInstalledOrNotSyncedIsIneligible(t *testing.T) {
	a := member("a", PhaseConnected, 0)
	a.Installed = false
	b := member("b", PhaseConnected, 0)
	b.CatalogDigest = ""
	d := Decide(pool(0), []Member{a, b, member("c", PhaseConnected, 3)})
	if d.Kind != Run || d.Member.Name != "c" {
		t.Fatalf("got %v on %q, want c", d.Kind, d.Member.Name)
	}
}

func TestExpectedCatalog_MajorityThenNewest(t *testing.T) {
	mk := func(name, digest string, at time.Time) Member {
		m := member(name, PhaseConnected, 0)
		m.CatalogDigest, m.CatalogChangedAt = digest, at
		return m
	}
	if got := ExpectedCatalog([]Member{mk("a", "x", t0), mk("b", "x", t0), mk("c", "y", t0.Add(time.Hour))}); got != "x" {
		t.Fatalf("majority: got %q", got)
	}
	if got := ExpectedCatalog([]Member{mk("a", "x", t0), mk("b", "y", t0.Add(time.Minute))}); got != "y" {
		t.Fatalf("tie: got %q, want the newest", got)
	}
	failed := mk("c", "z", t0)
	failed.Phase = PhaseFailed
	if got := ExpectedCatalog([]Member{failed}); got != "" {
		t.Fatalf("a failed member's catalog counted: %q", got)
	}
}

// Ties, over the rows the store reads. Two members that differ are always one.
func TestAgreedCatalog_Ties(t *testing.T) {
	cur, old := `[{"slug":"pr","content_hash":"NEW"}]`, `[{"slug":"pr","content_hash":"OLD"}]`
	at := func(h int) *time.Time { v := t0.Add(time.Duration(h) * time.Hour); return &v }
	row := func(id string, wf *string, changed, pushed *time.Time) core.MachinePoolMemberRow {
		return core.MachinePoolMemberRow{DaemonID: id, Name: id, Phase: "connected", Installed: true, WorkflowsJSON: wf, CatalogChangedAt: changed, CatalogPushedAt: pushed}
	}
	dirty := func(r core.MachinePoolMemberRow, states string) core.MachinePoolMemberRow {
		r.RepoStatesJSON = &states
		return r
	}
	for _, tc := range []struct {
		name string
		rows []core.MachinePoolMemberRow
		want string // the member whose catalog is agreed on
	}{
		{"old files uploaded again do not win", []core.MachinePoolMemberRow{row("current", &cur, at(5), at(5)), row("stuck", &old, at(1), at(9))}, "current"},
		{"no change time yet: both read their last push, as before", []core.MachinePoolMemberRow{row("a", &old, nil, at(1)), row("b", &cur, nil, at(2))}, "b"},
		{"a member with no change time does not drop out for it", []core.MachinePoolMemberRow{row("current", &cur, nil, at(5)), row("stuck", &old, at(1), at(9))}, "current"},
		{"uncommitted changes rank last, however new", []core.MachinePoolMemberRow{row("clean", &old, at(1), at(1)),
			dirty(row("edited", &cur, at(9), at(9)), `[{"repo":"","branch":"main"},{"repo":"api","branch":"main","dirty":true}]`)}, "clean"},
		{"unreadable git state is no uncommitted change", []core.MachinePoolMemberRow{row("a", &old, at(1), at(1)), dirty(row("b", &cur, at(2), at(2)), `{`)}, "b"},
		{"a late sync to old files does not make them new", []core.MachinePoolMemberRow{row("n1", &cur, at(5), at(5)), row("n2", &cur, at(6), at(6)),
			row("o1", &old, at(1), at(1)), row("late", &old, at(8), at(8))}, "n1"},
		{"a majority beats newer files, dirty or not", []core.MachinePoolMemberRow{dirty(row("m1", &old, at(1), at(1)), `[{"repo":"","dirty":true}]`), row("m2", &old, at(1), at(1)), row("newer", &cur, at(9), at(9))}, "m1"},
		{"one member always agrees with itself", []core.MachinePoolMemberRow{dirty(row("only", &old, nil, nil), `[{"repo":"","dirty":true}]`)}, "only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			byID := map[string]core.MachinePoolMemberRow{}
			for _, r := range tc.rows {
				byID[r.DaemonID] = r
			}
			want, err := CatalogDigest(byID[tc.want].WorkflowsJSON, nil)
			if err != nil {
				t.Fatal(err)
			}
			for range 20 { // map order
				_, got, err := AgreedCatalog(context.Background(), fakeReader{pool: &core.MachinePool{ID: "p"}, members: tc.rows}, "u", "p", "proj")
				if err != nil || got != want {
					t.Fatalf("agreed on %q (%v), want %s's catalog %q", got, err, tc.want, want)
				}
			}
		})
	}
}

func TestExpectedCatalog_EqualTimesAreStable(t *testing.T) {
	a, b := member("a", PhaseConnected, 0), member("b", PhaseConnected, 0)
	a.CatalogDigest, b.CatalogDigest = "y", "x"
	for range 20 {
		if got := ExpectedCatalog([]Member{a, b}); got != "x" {
			t.Fatalf("equal times: got %q, want the same answer every time (x)", got)
		}
	}
}

// The owner's acceptance case: a fake three-member pool where one member dies
// in the middle of a run. B is placed on, dies, and every later placement
// lands on A or C; B's still-live run is neither counted against A and C nor
// lets anything new land on B. When B comes back current it is used again.
func TestPlacement_MemberDiesMidRun(t *testing.T) {
	p := pool(2)
	members := map[string]*Member{}
	for _, n := range []string{"a", "b", "c"} {
		m := member(n, PhaseConnected, 0)
		members[n] = &m
	}
	snapshot := func() []Member {
		return []Member{*members["a"], *members["b"], *members["c"]}
	}
	place := func() Decision {
		d := Decide(p, snapshot())
		if d.Kind == Run {
			members[d.Member.Name].LiveRuns++
			members[d.Member.Name].PoolRuns++
		}
		return d
	}

	// Three runs spread one per member.
	got := map[string]int{}
	for i := 0; i < 3; i++ {
		got[place().Member.Name]++
	}
	if got["a"] != 1 || got["b"] != 1 || got["c"] != 1 {
		t.Fatalf("first three runs = %v, want one per member", got)
	}

	// B's kata VM dies mid-run: its run is still live in the database.
	members["b"].Phase = PhaseDisconnected
	if eligible := Eligible(snapshot()); len(eligible) != 2 {
		t.Fatalf("eligible after B died = %d, want 2", len(eligible))
	}
	for i := 0; i < 2; i++ {
		d := place()
		if d.Kind != Run || d.Member.Name == "b" {
			t.Fatalf("placement %d after B died: %v on %q", i, d.Kind, d.Member.Name)
		}
	}
	// A and C are full (2/2), B is down: the next run waits, naming why.
	d := place()
	if d.Kind != Queue || !strings.Contains(d.Reason(p.Name), "b: "+ReasonDisconnected) {
		t.Fatalf("got %v %q, want queue naming b disconnected", d.Kind, d.Reason(p.Name))
	}

	// Per-member concurrency of 2: B's live run of this workflow keeps its
	// slot (it holds one until it ends), so A and C still get their full 2.
	if c := PerMemberCapacity(snapshot(), 2, map[string]int{"id-b": 1}); c != 2+1+2 {
		t.Fatalf("capacity with B down = %d, want 5 (2 + B's held 1 + 2)", c)
	}

	// B's run ends (Stage 3 / #1889) and B comes back on the pool's catalog.
	members["b"].LiveRuns, members["b"].PoolRuns, members["b"].Phase = 0, 0, PhaseConnected
	if d := place(); d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("after B recovered: %v on %q, want b", d.Kind, d.Member.Name)
	}
}

func TestPerMemberCapacity_ScalesWithMembers(t *testing.T) {
	ms := []Member{member("a", PhaseConnected, 0), member("b", PhaseSuspended, 0)}
	if got := PerMemberCapacity(ms, 4, nil); got != 8 {
		t.Fatalf("2 members x 4 = %d", got)
	}
	ms = append(ms, member("c", PhaseStarting, 0))
	if got := PerMemberCapacity(ms, 4, nil); got != 12 {
		t.Fatalf("adding a member: %d, want 12", got)
	}
	gone := member("d", PhaseRemoved, 0)
	if got := PerMemberCapacity(append(ms, gone), 4, nil); got != 12 {
		t.Fatalf("a removed member with no runs added capacity: %d", got)
	}
	if got := PerMemberCapacity(nil, 4, nil); got != 0 {
		t.Fatalf("empty pool: %d", got)
	}
}

// Several workflows share a pool. When a member dies holding four runs of
// OTHER workflows, this workflow's cap drops to the healthy members' share:
// unrelated load on the dead member holds none of its slots.
func TestPerMemberCapacity_CountsOnlyThisWorkflowsHeldSlots(t *testing.T) {
	dead := member("b", PhaseDisconnected, 4) // 4 live runs, all other workflows'
	ms := []Member{member("a", PhaseConnected, 0), dead}
	if got := PerMemberCapacity(ms, 4, nil); got != 4 {
		t.Fatalf("cap = %d, want 4: other workflows' runs on a dead member raised it", got)
	}
	// One of the four is this workflow's: it keeps that one slot.
	if got := PerMemberCapacity(ms, 4, map[string]int{"id-b": 1}); got != 5 {
		t.Fatalf("cap = %d, want 5", got)
	}
	// Never more than per_member for one member, whatever is recorded.
	if got := PerMemberCapacity(ms, 4, map[string]int{"id-b": 9}); got != 8 {
		t.Fatalf("cap = %d, want 8", got)
	}
}

type fakeReader struct {
	pool    *core.MachinePool
	members []core.MachinePoolMemberRow
}

func (f fakeReader) GetMachinePoolForUser(_ context.Context, userID, id string) (*core.MachinePool, error) {
	if id != f.pool.ID {
		return nil, core.ErrMachinePoolNotFound
	}
	return f.pool, nil
}

func (f fakeReader) ListMachinePoolMembers(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
	return f.members, nil
}

// The agreed catalog is the majority's, read from a member that holds it,
// even when another member (or another machine) pushed a newer one.
func TestAgreedCatalog_MajorityMemberEvenWhenANewerCatalogExists(t *testing.T) {
	a, b := `[{"slug":"pr-review","content_hash":"A"}]`, `[{"slug":"pr-review","content_hash":"B"}]`
	old, newer := t0, t0.Add(time.Hour)
	r := fakeReader{pool: &core.MachinePool{ID: "p"}, members: []core.MachinePoolMemberRow{
		{DaemonID: "d-c", Name: "c", Phase: "connected", Installed: true, WorkflowsJSON: &b, CatalogPushedAt: &newer},
		{DaemonID: "d-b", Name: "b", Phase: "connected", Installed: true, WorkflowsJSON: &a, CatalogPushedAt: &old},
		{DaemonID: "d-a", Name: "a", Phase: "failed", Installed: true, WorkflowsJSON: &a, CatalogPushedAt: &old},
		{DaemonID: "d-d", Name: "d", Phase: "suspended", Installed: true, WorkflowsJSON: &a, CatalogPushedAt: &old},
	}}
	daemon, digest, err := AgreedCatalog(context.Background(), r, "u", "p", "proj")
	wantDigest, _ := CatalogDigest(&a, nil)
	if err != nil || digest != wantDigest || daemon != "d-b" {
		t.Fatalf("got %s %s %v, want d-b (first usable member on A; a failed)", daemon, digest, err)
	}
	empty := fakeReader{pool: &core.MachinePool{ID: "p"}}
	if _, _, err := AgreedCatalog(context.Background(), empty, "u", "p", "proj"); !errors.Is(err, ErrNoAgreedCatalog) {
		t.Fatalf("empty pool: %v", err)
	}
}

func TestMatches(t *testing.T) {
	if !Matches(map[string]string{"pool": "cicd", "size": "2xl"}, map[string]string{"pool": "cicd"}) {
		t.Fatal("superset should match")
	}
	if Matches(map[string]string{"pool": "other"}, map[string]string{"pool": "cicd"}) || Matches(nil, map[string]string{"pool": "cicd"}) {
		t.Fatal("mismatch matched")
	}
	if Matches(map[string]string{"pool": "cicd"}, nil) {
		t.Fatal("an empty selector must match nothing")
	}
}

func TestCatalogDigest_IgnoresOrderAndIsContentSensitive(t *testing.T) {
	a := `[{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"},{"slug":"cp-merge","yaml_content":"y","content_hash":"h2"}]`
	b := `[{"slug":"cp-merge","yaml_content":"y","content_hash":"h2"},{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"}]`
	c := `[{"slug":"cp-merge","yaml_content":"y","content_hash":"h3"},{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"}]`
	da, err := CatalogDigest(&a, nil)
	if err != nil {
		t.Fatal(err)
	}
	db, _ := CatalogDigest(&b, nil)
	dc, _ := CatalogDigest(&c, nil)
	if da != db {
		t.Fatal("order changed the digest")
	}
	if da == dc {
		t.Fatal("a content change did not change the digest")
	}
	if d, _ := CatalogDigest(nil, nil); d != "" {
		t.Fatalf("no catalog = %q, want empty", d)
	}
	bad := "{"
	if _, err := CatalogDigest(&bad, nil); err == nil {
		t.Fatal("malformed JSON accepted")
	}
}
