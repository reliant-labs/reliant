package core

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"
)

// ErrMachinePoolNotFound is a pool that does not exist, or is not the
// caller's.
var ErrMachinePoolNotFound = errors.New("machine pool not found")

// ErrMachinePoolInUse is a pool a trigger still runs on: it cannot be deleted.
var ErrMachinePoolInUse = errors.New("machine pool is used by a trigger")

// ErrInvalidMachinePoolReservation is a pool whose reserved slots the schema
// refuses: reserved_slots must be below a nonzero max_runs_per_member, with
// reserved_min_priority >= 1.
var ErrInvalidMachinePoolReservation = errors.New("reserved_slots must be below a nonzero max_runs_per_member, with reserved_min_priority at least 1")

// MachinePoolMemberLimit is one machine's own limits in a pool.
type MachinePoolMemberLimit struct {
	// MaxRuns replaces MaxRunsPerMember on this machine (at least 1).
	MaxRuns int `json:"max_runs"`
	// ReservedSlots replaces the pool's ReservedSlots on this machine; nil is
	// the pool's own.
	ReservedSlots *int `json:"reserved_slots,omitempty"`
}

// DefaultMemberIdleTimeout is a pool member's idle timeout when the pool sets
// none: shorter than a machine's own default (30m), because a pool member
// wakes per burst of work and an awake idle 2xl costs ~$1.65/h.
const DefaultMemberIdleTimeout = "10m"

// MachinePool is a named set of the owner's machines: those whose durable
// labels contain Selector (dev-docs/design/machine-pools.md).
type MachinePool struct {
	ID       string
	UserID   string
	Name     string
	Selector map[string]string
	// MinMembers is advisory; MaxMembers bounds a scale-up (0: never grows).
	MinMembers int
	MaxMembers int
	MemberSize string
	// MaxRunsPerMember bounds the live runs the pool places on one member
	// (0: no bound).
	MaxRunsPerMember int
	// MemberIdleTimeout is how long a member may sit idle before it sleeps
	// (a Go duration; default DefaultMemberIdleTimeout).
	MemberIdleTimeout string
	// ReservedSlots is how many of MaxRunsPerMember slots on every member
	// only a run of placement priority >= ReservedMinPriority may use
	// (0: none reserved). 0 <= ReservedSlots < MaxRunsPerMember, and
	// ReservedMinPriority >= 1, when it is set.
	ReservedSlots       int
	ReservedMinPriority int
	// MemberLimits are the machines, by id, whose limits differ from
	// MaxRunsPerMember and ReservedSlots (LimitsOn). An entry may name a
	// machine that is not a member (yet).
	MemberLimits map[string]MachinePoolMemberLimit
	// KeepReservedSlots, KeepReservedMinPriority and KeepMemberLimits are
	// write-only presence flags: PutMachinePool preserves these fields
	// atomically when true.
	KeepReservedSlots       bool
	KeepReservedMinPriority bool
	KeepMemberLimits        bool
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// LimitsOn is the run limit (0: none) and the reserved slots on one machine:
// its entry in MemberLimits, else the pool's own. A pool with no run limit has
// none on any machine.
func (p *MachinePool) LimitsOn(daemonID string) (maxRuns, reserved int) {
	maxRuns, reserved = p.MaxRunsPerMember, p.ReservedSlots
	if maxRuns <= 0 {
		return 0, 0
	}
	if own, ok := p.MemberLimits[daemonID]; ok {
		maxRuns = own.MaxRuns
		if own.ReservedSlots != nil {
			reserved = *own.ReservedSlots
		}
	}
	return maxRuns, reserved
}

// ValidateReservation checks the effective reservation, on every machine with
// limits of its own too, after merging omitted fields.
func (p *MachinePool) ValidateReservation() error {
	if err := p.validatePoolReservation(); err != nil {
		return err
	}
	return p.validateMemberLimits()
}

// validateMemberLimits refuses an entry placement could not use: slots are
// counted only on a pool with a run limit, and each machine keeps at least one
// slot for every run.
func (p *MachinePool) validateMemberLimits() error {
	if len(p.MemberLimits) == 0 {
		return nil
	}
	if p.MaxRunsPerMember == 0 {
		return errors.New("member_limits needs max_runs_per_member: the limit of every machine without an entry (set it, or clear member_limits)")
	}
	for _, id := range slices.Sorted(maps.Keys(p.MemberLimits)) {
		if id == "" {
			return errors.New("member_limits: a machine id is empty")
		}
		if own := p.MemberLimits[id]; own.MaxRuns < 1 {
			return fmt.Errorf("member_limits of machine %s: max_runs must be at least 1 (to keep runs off a machine, take away the label the pool selects)", id)
		} else if own.ReservedSlots != nil && *own.ReservedSlots < 0 {
			return fmt.Errorf("member_limits of machine %s: reserved_slots cannot be negative", id)
		}
		maxRuns, reserved := p.LimitsOn(id)
		if reserved >= maxRuns {
			return fmt.Errorf("member_limits of machine %s: reserved_slots (%d) must be below its max_runs (%d), leaving at least one slot for every run (set reserved_slots for this machine)", id, reserved, maxRuns)
		}
		if reserved > 0 && p.ReservedMinPriority < 1 {
			return fmt.Errorf("member_limits of machine %s: reserved_slots (%d) needs reserved_min_priority of at least 1 on the pool", id, reserved)
		}
	}
	return nil
}

func (p *MachinePool) validatePoolReservation() error {
	if p.ReservedSlots < 0 {
		return errors.New("reserved_slots cannot be negative")
	}
	if p.ReservedMinPriority < math.MinInt32 || p.ReservedMinPriority > math.MaxInt32 {
		return fmt.Errorf("reserved_min_priority must be between %d and %d", math.MinInt32, math.MaxInt32)
	}
	if p.ReservedSlots == 0 {
		return nil
	}
	if p.MaxRunsPerMember == 0 {
		return fmt.Errorf("reserved_slots (%d) needs max_runs_per_member: slots are reserved out of a member's run limit, and the pool has none (set max_runs_per_member, or reserved_slots 0)", p.ReservedSlots)
	}
	if p.ReservedSlots >= p.MaxRunsPerMember {
		return fmt.Errorf("reserved_slots (%d) must be below max_runs_per_member (%d), leaving at least one slot on each member for every run", p.ReservedSlots, p.MaxRunsPerMember)
	}
	if p.ReservedMinPriority < 1 {
		return fmt.Errorf("reserved_slots (%d) needs reserved_min_priority of at least 1: the placement priority a run needs to use them (a run's priority defaults to 0)", p.ReservedSlots)
	}
	return nil
}

// MachinePoolMemberRow is one of a pool's machines with what placement reads
// about it, for one project. Installed and the catalog are about that
// project; with no project they are false and nil.
type MachinePoolMemberRow struct {
	DaemonID string
	Name     string
	Size     string
	// Phase is the trigger machine_state vocabulary: connected, starting,
	// suspended, disconnected or failed.
	Phase     string
	Installed bool
	// Verified: the checkout was seen on the machine's disk since its current
	// connection (project_daemons.verified_at >= daemon_attachment.attached_at).
	Verified bool
	// Restarting: the machine is connected and its daemon reports it is
	// draining for a restart (DaemonUpgrade.Restarting).
	Restarting      bool
	WorkflowsJSON   *string
	PresetsJSON     *string
	CatalogPushedAt *time.Time
	// CatalogChangedAt is when the content of those workflows or presets last
	// changed on this machine; nil when unknown (CatalogPushedAt is then the
	// latest it can have been).
	CatalogChangedAt *time.Time
	// RepoStatesJSON is the git state they were synced from
	// (config.SyncedRepoState), nil when the machine reported none.
	RepoStatesJSON *string
	// LiveRuns is how many chats the pool placed on this machine have a live
	// run: a trigger-placed chat whose root run is live, or a live run
	// placement (RunMachinePlacement), counted once per chat. Read for a
	// labels placement (no pool), it is every pool's live runs there.
	LiveRuns int
	// MachineLiveRuns is every live run on this machine however it got
	// there: pinned to it by id, placed by any pool or by labels, or opened
	// there. It is the load placement balances and max_runs_per_member
	// bounds.
	MachineLiveRuns int
	// CPUs is the CPU count the machine's daemon last reported (its
	// heartbeat's machine stats: the cgroup CPU quota, or nproc); 0 when it
	// is not attached or reported none.
	CPUs float64
}

// MachineLoadRow is one of a user's machines as the placement of a new chat
// weighs it (daemonplacement.PlaceNewChat).
type MachineLoadRow struct {
	DaemonID string
	// IsDefault: the owner made it their default machine.
	IsDefault bool
	// Connected: its attachment lease is fresh.
	Connected bool
	// Verified: the project's checkout was seen on its disk since it connected.
	Verified bool
	// Restarting: it is draining for a restart and takes no new tool call.
	Restarting bool
	// Degraded: its daemon reports it cannot start processes.
	Degraded bool
	// StorageState is the disk report the gateway last stored for it
	// (diskwatch.Decode); "" when it never reported one.
	StorageState string
	// LiveRuns is every live run on it however it got there, and CPUs the CPU
	// count its daemon last reported (0 when unknown).
	LiveRuns int
	CPUs     float64
	// LastChatAt is when the newest of the owner's recent chats on it was
	// created; zero when none of them is on it.
	LastChatAt time.Time
}
