// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func loopWithBudget(budget string) []byte {
	return []byte("name: capped\ninputs:\n  minutes: {type: integer, default: 10}\nentry: [work]\nnodes:\n- id: work\n  type: loop\n  while: iter.iteration < 3\n  budget: " + budget +
		"\n  inline:\n    entry: [a]\n    nodes:\n    - {id: a, type: run, command: 'true'}\n")
}

func TestLoopBudgetRoundTrips(t *testing.T) {
	t.Parallel()
	wf, err := ParseWorkflow(loopWithBudget(`{max_cost_usd: 2.5, max_minutes: "{{ inputs.minutes }}", max_tool_calls: 40}`))
	require.NoError(t, err)
	b := wf.GetNodes()[0].GetLoop().GetBudget()
	assert.InDelta(t, 2.5, b.GetMaxCostUsd().GetLiteral(), 1e-9)
	assert.Equal(t, "{{ inputs.minutes }}", b.GetMaxMinutes().GetExpr())
	assert.EqualValues(t, 40, b.GetMaxToolCalls().GetLiteral())

	data, err := MarshalWorkflow(wf)
	require.NoError(t, err)
	again, err := ParseWorkflow(data)
	require.NoError(t, err)
	assert.True(t, proto.Equal(b, again.GetNodes()[0].GetLoop().GetBudget()), "%s", data)
}

// What names no cap, or gives one no number, is refused: read as nothing, it
// would leave the loop uncapped.
func TestLoopBudgetRefusesWhatIsNoCap(t *testing.T) {
	t.Parallel()
	for budget, want := range map[string]string{
		"{max_cost: 5}":          `unknown key "max_cost"`,
		"{maxMinutes: 5}":        `unknown key "maxMinutes"`,
		"{max_cost_usd: }":       "max_cost_usd has no value; give it a number, 0 for no cap",
		"{max_minutes: null}":    "max_minutes has no value",
		`{max_tool_calls: ""}`:   "max_tool_calls has no value",
		"{max_cost_usd: five}":   "cannot decode",
		"{max_minutes: 0.5}":     "max_minutes must be a whole number, got 0.5",
		"{max_tool_calls: 0.9}":  "max_tool_calls must be a whole number",
		"{max_tool_calls: true}": "cannot decode",
		"5":                      "expected mapping",
		"null":                   "expected mapping",
		"[{max_minutes: 5}]":     "expected mapping",
	} {
		_, err := ParseWorkflow(loopWithBudget(budget))
		assert.ErrorContains(t, err, want, budget)
	}
	_, err := ParseWorkflow(loopWithBudget("{max_cost_usd: 0, max_minutes: 0, max_tool_calls: 0}"))
	assert.NoError(t, err)
}

// A cap beside an inline loop's own keys, or under a misspelt `budget`, is
// refused unless the body takes it as an input.
func TestLoopRefusesAMisplacedBudget(t *testing.T) {
	t.Parallel()
	loop := func(keys, inputs, command string) []byte {
		return []byte("name: capped\nentry: [work]\nnodes:\n- id: work\n  type: loop\n  " + keys +
			"\n  inline:\n    inputs: " + inputs + "\n    entry: [a]\n    nodes:\n    - {id: a, type: run, command: \"" + command + "\"}\n")
	}
	const while = "while: iter.iteration < 3\n  "
	for name, tc := range map[string]struct{ keys, inputs, command, want string }{
		"a bare cost":               {keys: while + "max_cost_usd: 5", want: "write `budget: {max_cost_usd: ...}`"},
		"bare minutes":              {keys: while + "max_minutes: 5", want: `"max_minutes" is no key of a loop`},
		"bare tool calls":           {keys: while + "max_tool_calls: 5", want: `"max_tool_calls" is no key of a loop`},
		"a plural":                  {keys: while + "budgets: {max_minutes: 5}", want: "did you mean `budget`?"},
		"a capital":                 {keys: while + "Budget: {max_minutes: 5}", want: "did you mean `budget`?"},
		"swapped letters":           {keys: while + "bugdet: {max_minutes: 5}", want: "did you mean `budget`?"},
		"a parallel loop":           {keys: "parallel: true\n  items: \"{{ [1] }}\"\n  max_minutes: 5", want: "a parallel loop takes no budget"},
		"another input":             {keys: while + "max_minutes: 5", inputs: "{topic: {type: string}}", command: "echo {{ inputs.topic }}", want: "limit nothing"},
		"named in prose":            {keys: while + "max_minutes: 5", command: "echo check the inputs, then max_minutes", want: "limit nothing"},
		"read past a brace":         {keys: while + "max_minutes: 5", command: "echo {{ {'a': {'b': 1}}.a.b + inputs.max_minutes }}"},
		"read in a condition":       {keys: while + "max_minutes: 5", command: "true\", condition: \"inputs['max' + '_minutes'] > 1"},
		"looked for in a condition": {keys: while + "max_minutes: 5", command: "true\", condition: \"'max_minutes' in inputs"},
		"declared":                  {keys: while + "max_minutes: 5", inputs: "{max_minutes: {type: integer}}"},
		"read, undeclared":          {keys: while + "budgets: 5", command: "echo {{ inputs.budgets }}"},
		"read with ?":               {keys: while + "max_minutes: 5", command: "echo {{ inputs.?max_minutes.orValue(1) }}"},
		"all inputs read":           {keys: while + "max_minutes: 5", command: "echo {{ toJson(inputs) }}"},
		"read by the while":         {keys: "while: iter.iteration < inputs.max_minutes\n  max_minutes: 5"},
		"an explicit arg":           {keys: while + "args: {max_minutes: 5}"},
		"other keys":                {keys: while + "ask: hi\n  max_turns: 5\n  gadget: {size: 1}"},
	} {
		if tc.inputs == "" {
			tc.inputs = "{}"
		}
		wf, err := ParseWorkflow(loop(tc.keys, tc.inputs, tc.command))
		if tc.want != "" {
			assert.ErrorContains(t, err, tc.want, name)
			continue
		}
		require.NoError(t, err, name)
		// A definition is marshalled again before it runs.
		data, err := MarshalWorkflow(wf)
		require.NoError(t, err, name)
		_, err = ParseWorkflow(data)
		require.NoError(t, err, "%s: %s", name, data)
	}

	// The workflow a ref names is not at hand here: validation checks its args.
	_, err := ParseWorkflow([]byte("name: capped\nentry: [work]\nnodes:\n- {id: work, type: loop, while: iter.iteration < 3, ref: 'builtin://agent', max_minutes: 5}\n"))
	assert.NoError(t, err)
}
