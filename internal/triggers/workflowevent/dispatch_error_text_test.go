// Copyright (c) 2026 Reliant Labs
package workflowevent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
)

// quoting fails to evaluate with an error that quotes the run's summary.
const quoting = `timestamp(trigger.payload.summary) > timestamp("2020-01-01T00:00:00Z")`

const leftOut = "its text is left out, because it can quote what an end user wrote"

// firing is one firing of a run event.
type firing func(*core.RunEvent) error

// dispatched sends the event through Dispatch.
func dispatched(d *Dispatcher) firing {
	return func(ev *core.RunEvent) error {
		_, err := d.Dispatch(context.Background(), ev)
		return err
	}
}

// mapped fires an activation that takes end users' runs and maps an input from
// the event with an expression that quotes the run's summary when it fails.
// recorded is the definition of an earlier launch being resumed, if any.
func mapped(m *memory, tr *core.Trigger, recorded *core.TriggerEventDefinition) firing {
	spec := Spec{Source: Source{EndUserRuns: true},
		Inputs: map[string]string{"when": "{{ timestamp(trigger.payload.summary) }}"}}
	return func(ev *core.RunEvent) error {
		_, err := m.dispatcher().fire(context.Background(), nil, tr, spec, ev, nil, recorded)
		return err
	}
}

// failingSites are the ways a firing fails with an error about its event.
var failingSites = map[string]struct {
	arrange func(*testing.T, *memory) (firing, *core.Trigger)
	// prefix starts the detail or error whoever's run it is about.
	prefix string
	// retried sites return the error instead of recording it.
	retried bool
}{
	"the filter": {prefix: "filter error: ", arrange: func(t *testing.T, m *memory) (firing, *core.Trigger) {
		tr := m.watch(t, "reactor", Source{EndUserRuns: true})
		tr.Filter = quoting
		return dispatched(m.dispatcher()), tr
	}},
	"the input mapping": {arrange: func(t *testing.T, m *memory) (firing, *core.Trigger) {
		tr := m.watch(t, "reactor", Source{EndUserRuns: true})
		return mapped(m, tr, nil), tr
	}},
	"the launch's validation": {arrange: func(t *testing.T, m *memory) (firing, *core.Trigger) {
		m.launchErr = &launch.ValidationError{Reason: `invalid value "` + endUsersWords + `"`}
		return dispatched(m.dispatcher()), m.watch(t, "reactor", Source{EndUserRuns: true})
	}},
	"a launch to retry": {retried: true, prefix: "launch trigger ", arrange: func(t *testing.T, m *memory) (firing, *core.Trigger) {
		m.launchErr = errors.New("start refused: " + endUsersWords)
		return dispatched(m.dispatcher()), m.watch(t, "reactor", Source{EndUserRuns: true})
	}},
	"a recorded launch rebuilt": {retried: true, prefix: "rebuild the recorded launch ", arrange: func(t *testing.T, m *memory) (firing, *core.Trigger) {
		tr := m.watch(t, "reactor", Source{EndUserRuns: true})
		return mapped(m, tr, &core.TriggerEventDefinition{}), tr
	}},
}

// Not parallel: it captures the process's log.
func TestDispatch_ErrorTextOfAnEndUsersRunIsLeftOut(t *testing.T) {
	for name, site := range failingSites {
		for whose, marked := range map[string]bool{"an end user's run": true, "the owner's run": false} {
			t.Run(name+"/"+whose, func(t *testing.T) {
				var logs strings.Builder
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
				t.Cleanup(func() { slog.SetDefault(previous) })
				m := newMemory().withChats("run")
				fire, tr := site.arrange(t, m)
				ev := sourceEvent("run", "support", core.RunEventFailed, &marked)

				err := fire(ev)

				var said string
				if site.retried {
					require.Error(t, err)
					said = err.Error()
				} else {
					require.NoError(t, err)
					row := m.events[dedupeKey(tr.ID, ev.ID)]
					require.NotNil(t, row)
					require.Equal(t, core.TriggerEventFailed, row.Outcome, row.OutcomeDetail)
					said = row.OutcomeDetail
				}
				assert.True(t, strings.HasPrefix(said, site.prefix), said)
				if marked {
					assert.Contains(t, said, leftOut)
					assert.NotContains(t, said, endUsersWords)
					assert.NotContains(t, logs.String(), endUsersWords)
				} else {
					assert.Contains(t, said, endUsersWords)
					assert.NotContains(t, said, leftOut)
				}
			})
		}
	}
}
