package ledgerfile

import (
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// AD-HOC DEPLOY FREEZES on the machine ledger (pkg/release deploy_freeze.go
// has the model).
//
// The floors' layout: two append-only per-env logs, `freezes` (one
// release.DeployFreeze per line, never rewritten) and `freeze_lifts` (one lift
// per line, joined to its freeze by id at read time). A freeze ends at its
// EndsAt or when a lift names it; nothing is updated in place, so the history
// of both survives.

// FreezeLift is one lift line: the freeze it lifts and the lift itself.
type FreezeLift struct {
	FreezeID string `json:"freeze_id"`
	release.DeployFreezeLift
}

// FreezeChange is what one locked change to env's freezes records: freezes to
// add (the store assigns an empty ID and stamps SetAt) and lifts to append.
type FreezeChange struct {
	Freezes []release.DeployFreeze
	Lifts   []FreezeLift
}

// Freezes returns every ad-hoc freeze env has recorded, oldest first, each
// with its lift joined when it was lifted.
func (s *Store) Freezes(env string) ([]release.DeployFreeze, error) {
	var out []release.DeployFreeze
	err := s.withLock(func() error {
		var err error
		out, err = s.freezesLocked(env)
		return err
	})
	return out, err
}

func (s *Store) freezesLocked(env string) ([]release.DeployFreeze, error) {
	freezes, err := decodeAll(s.envPath("freezes", env), release.DeployFreeze.Validate)
	if err != nil {
		return nil, err
	}
	lifts, err := decodeAll[FreezeLift](s.envPath("freeze_lifts", env), nil)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]int, len(freezes))
	for i, f := range freezes {
		if f.Env != env {
			return nil, fmt.Errorf("%s line %d records env %q, not %q", s.envPath("freezes", env), i+1, f.Env, env)
		}
		byID[f.ID] = i
	}
	for _, l := range lifts {
		if i, ok := byID[l.FreezeID]; ok && freezes[i].Lift == nil {
			lift := l.DeployFreezeLift
			freezes[i].Lift = &lift
		}
	}
	return freezes, nil
}

// ChangeFreezes applies one change to env's freezes under the store's lock:
// decide reads every freeze (lifted included) and returns what to record (or
// an error, which records nothing). New freezes get an id and a SetAt here,
// lifts an At; the change as recorded is returned.
func (s *Store) ChangeFreezes(env string, decide func(freezes []release.DeployFreeze) (FreezeChange, error)) (FreezeChange, error) {
	var out FreezeChange
	err := s.withLock(func() error {
		freezes, err := s.freezesLocked(env)
		if err != nil {
			return err
		}
		change, err := decide(freezes)
		if err != nil {
			return err
		}
		out, err = s.recordFreezeChangeLocked(env, change)
		return err
	})
	return out, err
}

// NewFreezeID is the id the store gives a freeze recorded without one.
func NewFreezeID() string { return "frz-" + newID() }

func (s *Store) recordFreezeChangeLocked(env string, change FreezeChange) (FreezeChange, error) {
	now := time.Now().UTC().Truncate(time.Second)
	for i := range change.Freezes {
		f := &change.Freezes[i]
		if f.ID == "" {
			f.ID = NewFreezeID()
		}
		if f.SetAt.IsZero() {
			f.SetAt = now
		}
		if f.Env != env {
			return FreezeChange{}, fmt.Errorf("recording a freeze of %q in %s's log", f.Env, env)
		}
		if err := f.Validate(); err != nil {
			return FreezeChange{}, err
		}
		if err := appendRecord(s.envPath("freezes", env), *f); err != nil {
			return FreezeChange{}, err
		}
	}
	for i := range change.Lifts {
		l := &change.Lifts[i]
		if l.At.IsZero() {
			l.At = now
		}
		if err := appendRecord(s.envPath("freeze_lifts", env), *l); err != nil {
			return FreezeChange{}, err
		}
	}
	return change, nil
}
