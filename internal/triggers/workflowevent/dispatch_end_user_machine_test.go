// Copyright (c) 2026 Reliant Labs
package workflowevent

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// Saving such a trigger is refused; one whose declaration gained end_user_runs
// since records why an end user's run did not fire it, and still fires for the
// owner's own runs.
func TestDispatch_ATriggerWithAMachineRefusesAnEndUsersRun(t *testing.T) {
	t.Parallel()
	for name, give := range map[string]func(*core.Trigger){
		"a machine": func(t *core.Trigger) { t.DaemonID = "machine-1" },
		"a pool":    func(t *core.Trigger) { t.MachinePoolID = "pool-1" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory().withChats("their-run", "own-run")
			trigger := m.watch(t, "reactor", Source{EndUserRuns: true})
			give(trigger)

			res := dispatchOne(t, m.dispatcher(), sourceEvent("their-run", "support", core.RunEventFailed, yes()), trigger)
			assert.Equal(t, core.TriggerEventFailed, res.Outcome)
			assert.Equal(t, runevents.EndUserRunsHaveNoMachine, res.Detail)
			assert.Empty(t, m.specs, "nothing launches")

			own := dispatchOne(t, m.dispatcher(), sourceEvent("own-run", "support", core.RunEventFailed, no()), trigger)
			assert.Equal(t, core.TriggerEventLaunched, own.Outcome, own.Detail)
		})
	}
}
