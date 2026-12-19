// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// AutoPause pauses through the generated writes store, whose method is
// SystemPauseTrigger: the bare database handle (*db.TestDB) must not be
// mistaken for the pauser.
func TestTriggerPauserIsTheWritesStore(t *testing.T) {
	var _ TriggerPauser = store.TriggerWritesExtStore(nil)
	var bare any = (*db.TestDB)(nil)
	if _, ok := bare.(TriggerPauser); ok {
		t.Error("*db.TestDB satisfies TriggerPauser")
	}
}
