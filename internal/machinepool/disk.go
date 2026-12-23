// Copyright (c) 2026 Reliant Labs
package machinepool

import (
	"context"
	"fmt"
	"math"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/machinepreflight"
)

// A run may ask for free disk on the member it is placed on: its workflow's
// placement.min_free_disk, judged against the disk the member's daemon last
// reported, less what the runs a pool already placed there may still write
// (their placement.disk_per_run). The design: dev-docs/design/machine-pools.md,
// "Disk".
//
// A run that asks for none is placed as if this file did not exist: no disk is
// read, and no member is passed over for it.

// DiskReportMaxAge is how old a machine's stored disk report may be and still
// say how much room it has. This is the one definition of a stale report:
// past it, or with none, the machine's disk is unknown, and unknown is taken
// as having room ("could not measure" is not "full"). The gateway stores a
// connected machine's report at least every 5 minutes
// (tools_daemon diskReportRefresh), so a connected machine misses three
// before it reads as unknown, and one asleep longer than this is unknown: its
// disk may have been grown, or start empty, by the time it wakes.
const DiskReportMaxAge = 15 * time.Minute

// DiskNeed is the disk a run asks of the member it is placed on.
type DiskNeed = core.PlacementDisk

// MemberDisk is a member's disk as placement sees it now. The zero value is
// unknown, which never passes a member over.
type MemberDisk struct {
	// Known: the member reported its disk within DiskReportMaxAge.
	Known bool
	// FreeBytes and TotalBytes are the disk holding the member's home and
	// worktrees.
	FreeBytes  uint64
	TotalBytes uint64
	// ReservedBytes is what the live runs pools placed on the member may
	// still write.
	ReservedBytes uint64
}

// headroom is the largest min_free_disk d satisfies now.
func (d MemberDisk) headroom() uint64 {
	switch {
	case !d.Known:
		return math.MaxUint64
	case d.FreeBytes <= d.ReservedBytes:
		return 0
	default:
		return d.FreeBytes - d.ReservedBytes
	}
}

// hasRoom reports whether m has the disk need asks for now.
func (m Member) hasRoom(need DiskNeed) bool {
	return need.MinFreeBytes == 0 || m.Disk.headroom() >= need.MinFreeBytes
}

// diskReason is why m, without the room need asks for, is passed over: "not
// enough disk (85 GiB free, 20 GiB of it kept for runs already here; the run
// needs 100 GiB)".
func (m Member) diskReason(need DiskNeed) string {
	kept := ""
	if m.Disk.ReservedBytes > 0 {
		kept = fmt.Sprintf(", %s of it kept for runs already here", machinepreflight.FormatBytes(m.Disk.ReservedBytes))
	}
	return fmt.Sprintf("%s (%s free%s; the run needs %s)", ReasonDisk,
		machinepreflight.FormatBytes(m.Disk.FreeBytes), kept, machinepreflight.FormatBytes(need.MinFreeBytes))
}

// neverFits reports whether no member's whole disk is as large as need asks
// to be free, so no wait can end. A member whose disk is unknown might be.
func neverFits(members []Member, need DiskNeed) bool {
	if need.MinFreeBytes == 0 || len(members) == 0 {
		return false
	}
	for _, m := range members {
		if !m.Disk.Known || m.Disk.TotalBytes >= need.MinFreeBytes {
			return false
		}
	}
	return true
}

// neverReason is a Never decision in one line, naming every member's size.
func (d Decision) neverReason(poolName string) string {
	text := fmt.Sprintf("no machine in pool %s can ever run this: the workflow's placement.min_free_disk asks for %s free, more than any member's whole disk (",
		poolName, machinepreflight.FormatBytes(d.Disk.MinFreeBytes))
	for i, s := range d.Skipped {
		if i > 0 {
			text += "; "
		}
		name := s.Name
		if name == "" {
			name = s.DaemonID
		}
		text += name + ": " + s.Reason
	}
	return text + "). Lower min_free_disk, or add a machine with a larger disk to the pool"
}

// DiskStore reads machines' disks. store.MachinePoolExtStore implements it.
type DiskStore interface {
	// ListMachineDisk is the stored disk report of each of daemonIDs that is
	// userID's, and the disk kept there for the live runs pools placed on it.
	ListMachineDisk(ctx context.Context, userID string, daemonIDs []string) ([]core.MachineDiskRow, error)
	// LockMachineDisk orders, for the enclosing transaction, the placements
	// that check or keep disk on one machine, whichever pool each is for. It
	// is taken after the pool's lock (LockMachinePool).
	LockMachineDisk(ctx context.Context, daemonID string) error
}

// withDisk is pool's members with their disks read, when one of needs asks for free
// disk; otherwise members as they are, and nothing is read.
func (p *Placer) withDisk(ctx context.Context, pool Pool, members []Member, needs ...DiskNeed) ([]Member, error) {
	if !asksForDisk(needs) || len(members) == 0 {
		return members, nil
	}
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.DaemonID
	}
	rows, err := p.store.ListMachineDisk(ctx, pool.UserID, ids)
	if err != nil {
		return nil, err
	}
	disks := make(map[string]MemberDisk, len(rows))
	for _, r := range rows {
		disks[r.DaemonID] = memberDisk(r, p.now())
	}
	out := append([]Member(nil), members...)
	for i := range out {
		out[i].Disk = disks[out[i].DaemonID]
	}
	return out, nil
}

// memberDisk is a machine's disk at now from its stored report.
func memberDisk(r core.MachineDiskRow, now time.Time) MemberDisk {
	rep := diskwatch.Decode(r.StorageState)
	v := diskwatch.HomeVolume(rep)
	if v == nil || v.TotalBytes == 0 || now.Sub(time.UnixMilli(rep.GetReportedAtMs())) > DiskReportMaxAge {
		return MemberDisk{}
	}
	return MemberDisk{Known: true, FreeBytes: freeOf(v), TotalBytes: v.TotalBytes, ReservedBytes: r.ReservedBytes}
}

func freeOf(v *reliantv1.DiskVolume) uint64 { return min(v.FreeBytes, v.TotalBytes) }

// lockDisk is the first disk step of the slot guard, after the pool's lock: a
// run that checks member's disk or keeps some of it does so alone, across
// every pool the machine is in (LockMachineDisk). One that does neither takes
// no lock.
func (p *Placer) lockDisk(ctx context.Context, member Member, need DiskNeed) error {
	if need == (DiskNeed{}) {
		return nil
	}
	return p.store.LockMachineDisk(ctx, member.DaemonID)
}

// roomUnderLock is the disk check of the slot guard, under lockDisk: whether
// member still has the room need asks for, counting the runs any pool placed
// there since it was chosen.
func (p *Placer) roomUnderLock(ctx context.Context, pool Pool, member Member, need DiskNeed) (bool, error) {
	if need.MinFreeBytes == 0 {
		return true, nil
	}
	ms, err := p.withDisk(ctx, pool, []Member{member}, need)
	if err != nil {
		return false, err
	}
	return ms[0].hasRoom(need), nil
}

func asksForDisk(needs []DiskNeed) bool {
	for _, n := range needs {
		if n.MinFreeBytes > 0 {
			return true
		}
	}
	return false
}

// diskNeeds is the disk every waiter asks for.
func diskNeeds(ws []Waiter) []DiskNeed {
	out := make([]DiskNeed, len(ws))
	for i, w := range ws {
		out[i] = w.Disk
	}
	return out
}

// needs is the disk the run whose turn this is and every run ahead ask for.
func (t Turn) needs() []DiskNeed { return append(diskNeeds(t.Ahead), t.Disk) }

// memberSlots is the free slots of each member that can take a run now, for a
// queue in which some run asks for free disk: a slot is then not any run's
// alike, because the member it is on may lack the disk for one run and have
// it for another.
type memberSlots struct {
	members []Member
	slots   []freeSlots
	disks   []MemberDisk
}

func slotsByMember(pool Pool, members []Member) *memberSlots {
	s := &memberSlots{}
	for _, m := range runnable(members) {
		s.members = append(s.members, m)
		s.slots = append(s.slots, freeOn(pool, m))
		s.disks = append(s.disks, m.Disk)
	}
	return s
}

// take gives a run at priority that asks for need a slot, on the member with
// the least headroom that has enough (so the roomier ones stay for runs that
// need them), and keeps the run's disk there.
func (s *memberSlots) take(pool Pool, priority int, need DiskNeed) bool {
	best := -1
	for i, d := range s.disks {
		if !s.fits(i, pool, priority, need) {
			continue
		}
		if best < 0 || d.headroom() < s.disks[best].headroom() {
			best = i
		}
	}
	if best < 0 {
		return false
	}
	s.disks[best].ReservedBytes += need.PerRunBytes
	return s.slots[best].take(pool, priority)
}

// fits reports whether member i has a slot left for a run at priority, and
// the disk need asks for.
func (s *memberSlots) fits(i int, pool Pool, priority int, need DiskNeed) bool {
	return s.slots[i].has(pool, priority) && s.disks[i].headroom() >= need.MinFreeBytes
}

// open is the members a run at priority that asks for need could still take.
func (s *memberSlots) open(pool Pool, priority int, need DiskNeed) []Member {
	var out []Member
	for i, m := range s.members {
		if s.fits(i, pool, priority, need) {
			out = append(out, m)
		}
	}
	return out
}
