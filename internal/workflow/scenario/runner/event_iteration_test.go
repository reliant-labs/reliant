// Copyright (c) 2025 Reliant Labs
package runner

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/scenario"
)

// The body of a parallel loop runs once per item, all at the same time, so "the
// next event" went to whichever iteration asked first. An event that names its
// iteration answers that one alone, here in the opposite order to the one the
// events are written in, and one that names none answers what is left over.
const eventIterationYAML = `
name: event-iteration
entry: [looks]
outputs:
  said: "{{ [0, 1, 2].map(i, nodes.looks._results[string(i)].said) }}"
nodes:
  - id: looks
    type: loop
    parallel: true
    items: "{{ [0, 1, 2] }}"
    key: "{{ string(iter.item) }}"
    inline:
      entry: [look]
      outputs:
        said: "{{ nodes.look.response }}"
      nodes:
        - id: look
          type: workflow
          ref: builtin://autopilot-agent
          args: {tools: []}
`

func TestAnEventAnswersTheIterationItNames(t *testing.T) {
	t.Parallel()
	at := func(i int) *int { return &i }
	event := func(iteration *int, said string) scenario.SimulatedEvent {
		return scenario.SimulatedEvent{Node: "looks.look", BlackBox: true, Iteration: iteration, Output: map[string]any{"response": said, "completed": true}}
	}
	res := runYAMLScenario(t, eventIterationYAML, &scenario.Scenario{
		Name:   "each_its_own",
		Events: []scenario.SimulatedEvent{event(at(2), "third"), event(nil, "left over"), event(at(0), "first")},
		Expect: &scenario.Expectation{
			Outcome: scenario.OutcomeCompleted,
			Outputs: map[string]any{"said": []any{"first", "left over", "third"}},
		},
	})
	require.Empty(t, res.Mismatches, "error=%v", res.Execution.Error)

	// An event for an iteration that never runs is reported, not handed to another.
	res = runYAMLScenario(t, eventIterationYAML, &scenario.Scenario{
		Name:   "nobody_asked",
		Events: []scenario.SimulatedEvent{event(at(0), "first"), event(at(1), "second"), event(at(2), "third"), event(at(7), "nobody")},
	})
	require.NotEmpty(t, res.Mismatches)
}
