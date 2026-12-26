package migratekit

import (
	"context"
	"fmt"
)

// ForceStopped is Force for the one repair it is usually run for: a migration
// stopped part-way, and the schema is to step back to an earlier version so
// the next Up runs the stopped migration again.
//
// Force alone cannot make that repair safe to retry. A caller reads State,
// sees the schema dirty, and calls Force; but Force takes the run lock only
// inside the call, so between the read and the force another repair can clear
// the state and a deploy can apply on top of it. The stale Force then rewinds
// the version under work that already ran. A lock the caller takes on a
// session of its own does not close that either: if that session ends, the
// lock goes with it while the force carries on, on its own session.
//
// So ForceStopped checks and writes inside one critical section, on the one
// session that holds the run lock every Up and AutoMigrate holds (runlock.go).
// Under that lock it reads the state again and refuses, with a
// *ForceRefusedError and nothing written, unless:
//
//   - the schema is dirty at exactly stoppedAt, the version the caller saw
//     stopped; and
//   - version is a migration this binary embeds, below stoppedAt.
//
// Then it writes what Force writes, applied record included.
//
// The check and the writes share that session, so they share its fate. A
// session advisory lock is released only when the session ends (or unlocks
// it), and a session that ended runs nothing more: if the run lock is lost
// between the check and the writes, the writes fail with it rather than land
// after another run took the lock. The *sql.Conn the Migrator holds is never
// reconnected behind its back; a lost connection stays lost.
//
// What it does not do: step past the stopped migration, or to it. Recording a
// version at or above a migration that stopped records SQL as applied that
// may not have run; a caller who finished the stopped migration by hand and
// means to assert it has Force for that. And it has nothing below a stopped
// first migration to step back to; Force(-1) records no version.
func (mg *Migrator) ForceStopped(stoppedAt, version uint) error {
	ctx := context.Background()
	err := withRunLock(ctx, mg.conn, func() error {
		return withSessionLock(ctx, mg.conn, appliedLockKey, func() error {
			before, err := mg.State()
			if err != nil {
				return err
			}
			if err := checkStopped(mg.source, before, stoppedAt, version); err != nil {
				return err
			}
			if mg.afterStoppedCheck != nil {
				mg.afterStoppedCheck()
			}
			return mg.forceFrom(ctx, before, int(version))
		})
	})
	if err != nil {
		return fmt.Errorf("force migration version %d (stopped at %d): %w", version, stoppedAt, err)
	}
	return nil
}

// ForceRefusal says why ForceStopped refused.
type ForceRefusal string

// The reasons ForceStopped refuses. Each leaves the schema as it was.
const (
	// ForceNotDirty: no migration is stopped. Another repair may already
	// have run, and a later Up may have applied on top of it.
	ForceNotDirty ForceRefusal = "not-dirty"
	// ForceStoppedElsewhere: a migration is stopped, but not the one the
	// caller saw. The state changed since it was read.
	ForceStoppedElsewhere ForceRefusal = "stopped-elsewhere"
	// ForceNotBelow: the version is not below the stopped migration.
	ForceNotBelow ForceRefusal = "not-below"
	// ForceNotEmbedded: the version is not a migration this binary embeds.
	ForceNotEmbedded ForceRefusal = "not-embedded"
)

// ForceRefusedError is ForceStopped's refusal. State is the state it read
// under the run lock; nothing was written.
type ForceRefusedError struct {
	Reason    ForceRefusal
	StoppedAt uint
	Version   uint
	State     State
}

func (e *ForceRefusedError) Error() string {
	switch e.Reason {
	case ForceNotDirty:
		if !e.State.Applied {
			return fmt.Sprintf("nothing was forced: no migration has been applied, so none is stopped at %d", e.StoppedAt)
		}
		return fmt.Sprintf("nothing was forced: the schema is clean at version %d, not stopped at %d; another repair may already have run, read the state again", e.State.Version, e.StoppedAt)
	case ForceStoppedElsewhere:
		return fmt.Sprintf("nothing was forced: the schema is stopped at %d, not at %d; the state changed since it was read, read it again", e.State.Version, e.StoppedAt)
	case ForceNotBelow:
		return fmt.Sprintf("nothing was forced: version %d is not below the stopped migration %d; stepping back reruns the stopped migration, and forcing at or past it would record SQL as applied that may not have run", e.Version, e.StoppedAt)
	case ForceNotEmbedded:
		return fmt.Sprintf("nothing was forced: version %d is not a migration this binary embeds; step back to an embedded version below %d", e.Version, e.StoppedAt)
	}
	return fmt.Sprintf("nothing was forced: %s", e.Reason)
}

// checkStopped is ForceStopped's whole policy, over the state read under the
// run lock.
func checkStopped(source sourceSet, st State, stoppedAt, version uint) error {
	refuse := func(r ForceRefusal) error {
		return &ForceRefusedError{Reason: r, StoppedAt: stoppedAt, Version: version, State: st}
	}
	switch {
	case !st.Applied || !st.Dirty:
		return refuse(ForceNotDirty)
	case st.Version != stoppedAt:
		return refuse(ForceStoppedElsewhere)
	case version >= stoppedAt:
		return refuse(ForceNotBelow)
	case !source.has(version):
		return refuse(ForceNotEmbedded)
	}
	return nil
}
