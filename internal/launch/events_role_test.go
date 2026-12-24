// Copyright (c) 2025 Reliant Labs
package launch

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
)

// The trigger-event ledger is its own role: the bare database handle
// (*db.TestDB) carries none of the writes a launch makes on it, so it cannot
// stand in, and a
// launcher given a store without one is refused at construction rather than
// failing its first launch.
func TestBareHandleIsNotTheTriggerEventLedger(t *testing.T) {
	var bare any = (*db.TestDB)(nil)
	if _, ok := bare.(TriggerEventStore); ok {
		t.Error("*db.TestDB satisfies launch.TriggerEventStore")
	}
}

func TestNewRefusesAStoreWithoutTheLedger(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New(Deps{Store: s}) without TriggerEvents did not panic")
		}
	}()
	New(Deps{Locks: &MockOrgLocks{}, Store: &MockStore{}, Messages: nil, Installs: nil})
}
