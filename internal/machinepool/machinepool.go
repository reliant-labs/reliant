// Copyright (c) 2025 Reliant Labs

// Package machinepool places a run on one member of a machine pool: a named
// set of the owner's machines (those whose durable labels match the pool's
// selector) that a trigger or workflow targets instead of one machine.
//
// Decide is the whole policy, as a pure function over what placement knows
// about each member, so it is tested without a database. Placer gathers those
// inputs and asks for a wake. The design, and why each rule is the way it is:
// dev-docs/design/machine-pools.md.
//
//forge:exclude-contract: a pure placement policy (Decide) plus the Placer that feeds it; every read goes through the Store interface its caller passes, and the only state is the Placer's handles
package machinepool

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepreflight"
)

// Phase is a member's state as placement sees it: the same vocabulary a
// trigger shows for its machine (Trigger.machine_state).
type Phase string

const (
	PhaseConnected    Phase = "connected"
	PhaseStarting     Phase = "starting"
	PhaseSuspended    Phase = "suspended"
	PhaseDisconnected Phase = "disconnected"
	PhaseFailed       Phase = "failed"
	PhaseRemoved      Phase = "removed"
)

// Pool is a pool's definition, as placement needs it.
type Pool struct {
	ID       string
	UserID   string
	Name     string
	Selector map[string]string
	// MaxRunsPerMember bounds this pool's live placements on each member
	// (Member.PoolRuns) that has no limit of its own; 0 is no bound.
	MaxRunsPerMember int
	MinMembers       int
	MaxMembers       int
	MemberSize       string
	// ReservedSlots of a member's run limit are held for runs whose placement
	// priority is at least ReservedMinPriority (MemberCap); 0 reserves nothing.
	ReservedSlots       int
	ReservedMinPriority int
	// MemberLimits are the members, by daemon id, with a run limit and
	// reserved slots of their own (limitsOn).
	MemberLimits map[string]core.MachinePoolMemberLimit
}

// Member is one of the pool's machines, as placement sees it now.
type Member struct {
	DaemonID string
	Name     string
	Size     string
	Phase    Phase
	// LiveRuns is every live run on this member however it got there:
	// pinned to the machine by id, placed by this pool or another, or by
	// labels. It is the member's load: what the pool's run limit bounds and
	// placement balances, so a member busy with runs the pool did not place
	// is never taken for idle.
	LiveRuns int
	// PoolRuns is how many of LiveRuns this pool placed: the second
	// tie-break between equally loaded members.
	PoolRuns int
	// CPUs is the CPU count the member's daemon last reported, and PoolCPUs
	// the largest any member of the pool reported (WithPoolCPUs); 0 when
	// unknown. They weigh a member's load (Member.load), never its run limit.
	CPUs     float64
	PoolCPUs float64
	// Installed: the project is installed on this machine.
	Installed bool
	// Verified: the checkout was seen on the machine's disk since its current
	// connection. Only a connected member can be verified. A machine whose
	// disk is the pod's own (an ephemeral member) wakes with an empty disk
	// while Installed still holds, so a connected member takes runs only once
	// this is true.
	Verified bool
	// Restarting: the member is connected but draining for a restart (an
	// update), so it refuses new work until it is back, or until its daemon
	// gives the update up and serves again.
	Restarting bool
	// CatalogDigest is config.CatalogDigest of the project catalog this machine last
	// synced; "" when it has synced none.
	CatalogDigest string
	// CatalogChangedAt is when that catalog's files last changed on this
	// machine. Uploading the same files again does not move it.
	CatalogChangedAt time.Time
	// CatalogDirty: a checkout it was synced from had uncommitted changes
	// under .reliant.
	CatalogDirty bool
	// Disk is the member's disk, read only when a run being placed, or one
	// ahead of it, asks for free disk (Placer.withDisk); unknown otherwise.
	Disk MemberDisk
}

func (m Member) label() string {
	if m.Name != "" {
		return m.Name
	}
	return m.DaemonID
}

// Kind is what a placement decided.
type Kind int

const (
	// Queue: no member can take the run now; it waits and is placed again.
	Queue Kind = iota
	// Run on Member, which is connected and has its checkout.
	Run
	// Wake Member (suspended). The run is NOT pinned to it: it waits, and a
	// later placement puts it on the member once the member is connected and
	// its checkout verified (wake, then place).
	Wake
	// Never: every member's whole disk is smaller than the free disk the run
	// asks for, so waiting cannot help. The caller fails the run with Reason.
	Never
)

func (k Kind) String() string {
	switch k {
	case Run:
		return "run"
	case Wake:
		return "wake"
	case Never:
		return "never"
	default:
		return "queue"
	}
}

// Skip is a member placement passed over, and why.
type Skip struct {
	DaemonID string
	Name     string
	Reason   string
}

// Decision is a placement.
type Decision struct {
	Kind   Kind
	Member Member
	// ExpectedCatalog is the catalog digest every member must have to take
	// work; "" when no member has synced the project.
	ExpectedCatalog string
	// Skipped lists every member passed over, in member order, with why.
	Skipped []Skip
	// Ahead is how many runs of the pool's queue are ordered ahead of this
	// one (queue.go), and Priority the priority it is ordered at now (its
	// effective priority). Both are 0 for a pool with no queue.
	Ahead    int
	Priority int
	// Gated: a member could take the run, but the free slots are owed to
	// the runs ahead of it, so it waits its turn.
	Gated bool
	// Free is the free slots this run could use when it was Gated.
	Free int
	// Disk is the disk the run asked for.
	Disk DiskNeed
}

// Reason explains a Queue decision in one line, naming why each member was
// passed over: what a waiting run and its trigger's event show.
func (d Decision) Reason(poolName string) string {
	switch d.Kind {
	case Run:
		return fmt.Sprintf("placed on %s of pool %s", d.Member.label(), poolName)
	case Wake:
		return fmt.Sprintf("%s%s (waking %s; the run is placed once it is up and its checkout is verified)", WaitingPrefix, poolName, d.Member.label())
	case Never:
		return d.neverReason(poolName)
	}
	if len(d.Skipped) == 0 && !d.Gated {
		return fmt.Sprintf("%s%s: it has no members (label machines to match its selector)", WaitingPrefix, poolName)
	}
	parts := make([]string, 0, len(d.Skipped)+1)
	if d.Ahead > 0 {
		parts = append(parts, d.aheadText())
	}
	for _, s := range d.Skipped {
		name := s.Name
		if name == "" {
			name = s.DaemonID
		}
		parts = append(parts, name+": "+s.Reason)
	}
	return fmt.Sprintf("%s%s (%s)", WaitingPrefix, poolName, strings.Join(parts, "; "))
}

// aheadText is the run's place in the queue: "3 runs ahead at priority ≥ 0",
// and, when it was Gated, the free slots they are owed.
func (d Decision) aheadText() string {
	text := fmt.Sprintf("%d %s ahead at priority ≥ %d", d.Ahead, plural(d.Ahead, "run", "runs"), d.Priority)
	if d.Gated && d.Free > 0 {
		text += fmt.Sprintf(" for %d free %s", d.Free, plural(d.Free, "slot", "slots"))
	}
	return text
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Reasons a member is passed over.
const (
	ReasonNotInstalled   = "project not installed"
	ReasonNotSynced      = "project catalog not synced"
	ReasonCatalogDiffers = "catalog differs from the pool's"
	ReasonFull           = "full"
	ReasonFailed         = "failed to start"
	ReasonRemoved        = "removed"
	ReasonDisconnected   = "disconnected"
	ReasonStarting       = "starting"
	ReasonVerifying      = "connected; checking its checkout"
	ReasonRestarting     = "restarting for an update; takes no new runs until it is back"
	ReasonDisk           = "not enough disk"
	ReasonDiskTooSmall   = "its whole disk is"
)

// WaitingPrefix starts every reason a run waits for a pool with.
const WaitingPrefix = "waiting for a machine in pool "

// Decide places one run on pool's members, as a run outside any queue at
// priority 0: DecideTurn with the zero Turn.
func Decide(pool Pool, members []Member) Decision {
	return DecideTurn(pool, members, Turn{})
}

// DecideTurn places one run, at its turn in the pool's queue, on pool's
// members.
//
// Rules, in order (the design doc's "Placement"):
//
//  1. A member is eligible when the project is installed on it, it has not
//     failed or been removed, and its catalog equals the pool's expected
//     catalog (ExpectedCatalog: majority, not newest).
//  2. A connected eligible member with a slot free for the run's priority
//     (Pool.MemberCap: the member's own run limit, else the pool's; reserved
//     slots are only for high priority) whose checkout was verified since it
//     connected: Run, least loaded first (leastLoaded) — unless
//     the runs queued ahead of it are owed every slot it could use (Admits):
//     then it waits its turn (Queue, Gated). A member draining for a restart
//     is passed over: it refuses the run's first command. It is not waited
//     for like a starting one, since a drain can outlast waking another.
//  3. Else, if a member is on its way (starting, or connected and still
//     verifying its checkout): Queue. The run waits for that member rather
//     than waking another machine.
//  4. Else a suspended one: Wake. The run waits and is never pinned to a
//     member that is not up, because a member whose disk is the pod's own
//     comes up empty (wake, then place).
//  5. Else Queue.
//
// A run that asks for free disk (Turn.Disk) is never given, and never wakes, a
// member without the room; when it or a run ahead asks for some, it is given
// only a member the runs ahead leave it (leftFor); and one no member's whole disk could satisfy is
// Never. A run that asks for none is placed by the rules above alone.
//
// With no run ahead and no reserved slots this is placement as it was before
// the queue. Members are listed (Skipped) in name order; who wins a tie is
// leastLoaded's, never the name.
func DecideTurn(pool Pool, members []Member, turn Turn) Decision {
	ordered := sortedByName(members)
	expected := ExpectedCatalog(ordered)
	d := Decision{Kind: Queue, ExpectedCatalog: expected, Ahead: len(turn.Ahead), Priority: turn.Effective, Disk: turn.Disk}
	if neverFits(ordered, turn.Disk) {
		d.Kind = Never
		for _, m := range ordered {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonDiskTooSmall + " " + machinepreflight.FormatBytes(m.Disk.TotalBytes)})
		}
		return d
	}

	var connected, suspended []Member
	coming := false
	for _, m := range ordered {
		if reason := ineligible(m, expected); reason != "" {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: reason})
			continue
		}
		// A machine that is down says so before whether it is full: "full"
		// would send the owner looking at load rather than at the machine.
		if m.Phase == PhaseDisconnected {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonDisconnected})
			continue
		}
		if m.Restarting {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonRestarting})
			continue
		}
		if limit := pool.MemberCap(m, turn.Priority); limit > 0 && m.PoolRuns >= limit {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: pool.fullReason(m, turn.Priority)})
			continue
		}
		if !m.hasRoom(turn.Disk) {
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: m.diskReason(turn.Disk)})
			continue
		}
		switch m.Phase {
		case PhaseConnected:
			if !m.Verified {
				coming = true
				d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonVerifying})
				continue
			}
			connected = append(connected, m)
		case PhaseStarting:
			coming = true
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonStarting})
		case PhaseSuspended:
			suspended = append(suspended, m)
		default:
			d.Skipped = append(d.Skipped, Skip{DaemonID: m.DaemonID, Name: m.Name, Reason: ReasonDisconnected})
		}
	}

	switch {
	case len(connected) > 0:
		if len(turn.Ahead) > 0 {
			left, ok := leftFor(pool, members, turn)
			if !ok {
				// A slot is free, but the runs ahead are owed it: wait.
				d.Gated, d.Free = true, FreeFor(pool, withRoom(members, turn.Disk), turn.Priority)
				break
			}
			connected = among(connected, left)
		}
		d.Kind, d.Member = Run, leastLoaded(connected, turn.Key)
	case coming:
		// A member is on its way up: wait for it rather than wake another.
	case len(suspended) > 0:
		d.Kind, d.Member = Wake, leastLoaded(suspended, turn.Key)
	}
	return d
}

// fullReason is why m, full for a run at priority, is passed over: "full
// (8/8 runs)", and when slots are held back from the run's priority, how
// many and for which priority.
func (p Pool) fullReason(m Member, priority int) string {
	limit, reserved := p.limitsOn(m)
	if reserved > 0 && !p.mayUseReserved(priority) {
		return fmt.Sprintf("%s (%d/%d runs, %d reserved for priority ≥ %d)", ReasonFull, m.PoolRuns, p.MemberCap(m, priority), reserved, p.ReservedMinPriority)
	}
	return fmt.Sprintf("%s (%d/%d runs)", ReasonFull, m.PoolRuns, limit)
}

// sortedByName is a copy of members ordered by name, then id: the order
// members are listed in, and the agreed catalog's member is picked by.
func sortedByName(members []Member) []Member {
	ordered := append([]Member(nil), members...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Name != ordered[j].Name {
			return ordered[i].Name < ordered[j].Name
		}
		return ordered[i].DaemonID < ordered[j].DaemonID
	})
	return ordered
}

// ineligible is why m cannot take any work regardless of load, or "".
func ineligible(m Member, expected string) string {
	switch m.Phase {
	case PhaseRemoved:
		return ReasonRemoved
	case PhaseFailed:
		return ReasonFailed
	}
	if !m.Installed {
		return ReasonNotInstalled
	}
	if m.CatalogDigest == "" {
		return ReasonNotSynced
	}
	if m.CatalogDigest != expected {
		return ReasonCatalogDiffers
	}
	return ""
}

// takesRunsNow reports whether m can take a run now, load aside: eligible,
// connected, not draining for a restart, and with its checkout verified.
func takesRunsNow(m Member, expected string) bool {
	return ineligible(m, expected) == "" && m.Phase == PhaseConnected && !m.Restarting && m.Verified
}

// leastLoaded is the member with the lowest load (LeastLoaded), so a smaller
// machine fills in proportion to its size rather than to the same count as a
// large one. Equal loads go to the member with fewer runs this pool placed, and
// remaining ties to the member ranked first for this run by tieRank: spread
// across runs, the same answer for the same run, and never by name (name order
// sent every tie to the same machine).
func leastLoaded(ms []Member, key string) Member {
	return LeastLoaded(ms, func(a, b Member) bool {
		if a.PoolRuns != b.PoolRuns {
			return a.PoolRuns < b.PoolRuns
		}
		return tieRank(key, a) < tieRank(key, b)
	})
}

// LeastLoaded is the member of ms (non-empty, WithPoolCPUs) with the lowest
// load: its live runs over its CPU share. before orders equally loaded
// members. A pool places runs by it, and so does a new chat that names no
// machine (daemonplacement.PlaceNewChat).
func LeastLoaded(ms []Member, before func(a, b Member) bool) Member {
	best := ms[0]
	for _, m := range ms[1:] {
		if lm, lb := m.load(), best.load(); lm < lb || (lm == lb && before(m, best)) {
			best = m
		}
	}
	return best
}

// load weights machine-wide load by CPU share, independently of pool capacity.
func (m Member) load() float64 {
	return float64(m.LiveRuns) / m.cpuShare()
}

// tieRank orders equally loaded members for the run asking as key
// (rendezvous hashing): each run ranks the members its own way, so ties
// spread across runs, while asking again for the same run ranks them the
// same. A keyless ask (no queue key) ranks by member id alone.
func tieRank(key string, m Member) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.DaemonID))
	return h.Sum64()
}

// cpuShare is m's size relative to the pool's largest member, in (0, 1]: 1
// when either is unknown, or m is the largest.
func (m Member) cpuShare() float64 {
	if m.CPUs <= 0 || m.PoolCPUs <= 0 || m.CPUs >= m.PoolCPUs {
		return 1
	}
	return m.CPUs / m.PoolCPUs
}

// WithPoolCPUs sets every member's PoolCPUs to the most CPUs any of them
// reports: what Member.load weighs each member's load by.
func WithPoolCPUs(members []Member) []Member {
	most := 0.0
	for _, m := range members {
		most = max(most, m.CPUs)
	}
	for i := range members {
		members[i].PoolCPUs = most
	}
	return members
}

// ExpectedCatalog is the catalog digest a member must have to take work: the
// one held by the most members that could run work (any phase but failed and
// removed, installed and synced). A tie goes to a catalog some member synced
// from clean checkouts over one only uncommitted changes explain, then to the
// one whose files appeared last. A catalog appeared when the FIRST of its
// members got it: a member that syncs late to old files does not make them new.
//
// Majority, not newest: a machine that slept through merges pushes its stale
// catalog the moment it reconnects, which makes it the newest; newest-wins
// would let that one machine evict every current member. For the same reason a
// tie never reads when a catalog was pushed: with two members, the one whose
// sync is stuck won every tie by uploading its old files again.
//
// What a tie cannot tell: a machine moved BACK to older files (or added with
// them) got them last, so in an even split they win until it syncs. A revert on
// main looks the same, and there the older files are the right ones.
func ExpectedCatalog(members []Member) string {
	type tally struct {
		count    int
		clean    bool
		appeared time.Time
	}
	tallies := map[string]*tally{}
	for _, m := range members {
		if m.Phase == PhaseFailed || m.Phase == PhaseRemoved || !m.Installed || m.CatalogDigest == "" {
			continue
		}
		t := tallies[m.CatalogDigest]
		if t == nil {
			t = &tally{appeared: m.CatalogChangedAt}
			tallies[m.CatalogDigest] = t
		}
		t.count++
		t.clean = t.clean || !m.CatalogDirty
		if m.CatalogChangedAt.Before(t.appeared) {
			t.appeared = m.CatalogChangedAt
		}
	}
	best := ""
	for digest, t := range tallies {
		b := tallies[best]
		var wins bool
		switch {
		case b == nil:
			wins = true
		case t.count != b.count:
			wins = t.count > b.count
		case t.clean != b.clean:
			wins = t.clean
		case !t.appeared.Equal(b.appeared):
			wins = t.appeared.After(b.appeared)
		default:
			wins = digest < best
		}
		if wins {
			best = digest
		}
	}
	return best
}

// Matches reports whether a machine's labels contain every selector entry.
// An empty selector matches nothing: a pool must select its members.
func Matches(labels, selector map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// DefaultSelector is the selector a pool declared without one gets.
func DefaultSelector(name string) map[string]string {
	return map[string]string{"pool": name}
}
