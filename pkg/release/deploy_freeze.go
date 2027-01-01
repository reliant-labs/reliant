package release

// AD-HOC DEPLOY FREEZES: "freeze prod until Monday 09:00, incident" without a
// commit and a render (`forge env freeze set`). They are judged with the
// env's declared windows (forge.Freeze, delivery_controls.go) on one clock
// and under one set of rules: the env's Freeze mode, allow_rollback and
// override apply to both, and an env that declares no Freeze takes its
// defaults (enforce, rollbacks allowed, a person's recorded reason
// overrides).
//
// Floor-shaped: an append-only log of freezes and one of lifts, joined by id
// at read time, so a freeze is never edited — it ends at its EndsAt or is
// lifted, and the history of both survives. The machine ledger keeps the two
// logs for an env forge promotes itself; a control plane keeps the same
// records in its own tables for an env it holds.

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// DeployFreeze is one ad-hoc freeze of an env: promotions into it are
// refused from StartsAt until (not including) EndsAt, unless it was lifted.
type DeployFreeze struct {
	// ID is assigned by the ledger that recorded it.
	ID       string    `json:"id"`
	Env      string    `json:"env"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	// Reason is shown to whoever the freeze refuses.
	Reason string    `json:"reason"`
	SetBy  Actor     `json:"set_by,omitempty"`
	SetAt  time.Time `json:"set_at"`
	// Lift is set once the freeze was lifted before its end.
	Lift *DeployFreezeLift `json:"lift,omitempty"`
}

// DeployFreezeLift ends a freeze early, with why and by whom.
type DeployFreezeLift struct {
	Reason string    `json:"reason"`
	By     Actor     `json:"by,omitempty"`
	At     time.Time `json:"at"`
}

// Validate checks a freeze before it is recorded: an env, a reason, an end
// after its start, and no longer than [MaxFreezeWindow] (a freeze with no
// end in sight is the PINNED reconcile policy).
func (f DeployFreeze) Validate() error {
	switch {
	case strings.TrimSpace(f.Env) == "":
		return fmt.Errorf("%w: freeze names no environment", ErrInvalid)
	case f.StartsAt.IsZero() || f.EndsAt.IsZero():
		return fmt.Errorf("%w: freeze needs a start and an end", ErrInvalid)
	case !f.StartsAt.Before(f.EndsAt):
		return fmt.Errorf("%w: freeze ends (%s) before it starts (%s)", ErrInvalid, f.EndsAt.UTC().Format(time.RFC3339), f.StartsAt.UTC().Format(time.RFC3339))
	case f.EndsAt.Sub(f.StartsAt) > MaxFreezeWindow:
		return fmt.Errorf("%w: freeze is %s long, more than 31 days: a freeze with no end in sight is the PINNED reconcile policy", ErrInvalid, f.EndsAt.Sub(f.StartsAt).Round(time.Hour))
	}
	if err := validReason(f.Reason, true); err != nil {
		return fmt.Errorf("freeze: %w", err)
	}
	if f.Lift != nil {
		if err := validReason(f.Lift.Reason, true); err != nil {
			return fmt.Errorf("freeze lift: %w", err)
		}
	}
	return nil
}

// Lifted reports whether the freeze was lifted.
func (f DeployFreeze) Lifted() bool { return f.Lift != nil }

// Period is the freeze as a [FreezePeriod]: FreezeID names it, Window is
// empty.
func (f DeployFreeze) Period() FreezePeriod {
	return FreezePeriod{FreezeID: f.ID, Reason: f.Reason, Start: f.StartsAt, End: f.EndsAt}
}

// Standing reports whether the freeze still refuses at or after now: not
// lifted, and not yet over.
func (f DeployFreeze) Standing(now time.Time) bool {
	return !f.Lifted() && now.Before(f.EndsAt)
}

// StandingDeployFreezes are the freezes of fs that still refuse at or after
// now (in force, or yet to start), in their order.
func StandingDeployFreezes(fs []DeployFreeze, now time.Time) []DeployFreeze {
	var out []DeployFreeze
	for _, f := range fs {
		if f.Standing(now) {
			out = append(out, f)
		}
	}
	return out
}

// FreezesInForce is every freeze period holding at now: the occurrences of
// declared's windows (nil declares none) in window order, then the ad-hoc
// freezes not lifted, in theirs. It ignores the mode: the caller applies
// Mode, AllowRollback and Override, the same for both.
func FreezesInForce(declared *ShapeFreeze, adhoc []DeployFreeze, now time.Time) []FreezePeriod {
	var out []FreezePeriod
	if declared != nil {
		out = declared.ActivePeriods(now)
	}
	for _, f := range adhoc {
		if p := f.Period(); !f.Lifted() && p.Contains(now) {
			out = append(out, p)
		}
	}
	return out
}

// maxFreezeChain bounds how many back-to-back periods FreezeClearsAt follows:
// a chain longer than this is a declaration that never clears (every weekly
// window abutting the next), reported as the last end it reached.
const maxFreezeChain = 64

// FreezeClearsAt is the first instant at or after now at which no period of
// [FreezesInForce] holds: now itself when none does. A period that starts the
// moment another ends keeps the env frozen, so the chain is followed.
func FreezeClearsAt(declared *ShapeFreeze, adhoc []DeployFreeze, now time.Time) time.Time {
	t := now
	for range maxFreezeChain {
		in := FreezesInForce(declared, adhoc, t)
		if len(in) == 0 {
			return t
		}
		end := slices.MaxFunc(in, func(a, b FreezePeriod) int { return a.End.Compare(b.End) }).End
		if !end.After(t) {
			return t
		}
		t = end
	}
	return t
}
