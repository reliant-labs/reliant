// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func TestLoopBudgetValidation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ loop, reads, want string }{
		"valid":                       {"while: iter.iteration < 3\n  budget: {max_cost_usd: 2.5, max_minutes: '{{ inputs.minutes }}'}", "_budget_message", ""},
		"a negative cap":              {"while: iter.iteration < 3\n  budget: {max_cost_usd: -1}", "_iterations", "budget.max_cost_usd"},
		"a cap from an unknown input": {"while: iter.iteration < 3\n  budget: {max_minutes: '{{ inputs.nope }}'}", "_iterations", "nope"},
		"a parallel loop":             {"parallel: true\n  items: '{{ [1, 2] }}'\n  budget: {max_minutes: 5}", "_iterations", "parallel loop cannot use 'budget'"},
	} {
		t.Run(name, func(t *testing.T) {
			wf, err := wfyaml.ParseWorkflow([]byte("name: capped\ninputs:\n  minutes: {type: integer, default: 10}\nentry: [work]\nnodes:\n- id: work\n  type: loop\n  " + tc.loop +
				"\n  inline:\n    entry: [a]\n    nodes:\n    - {id: a, type: run, command: 'true'}\n- id: say\n  type: save_message\n  args: {role: assistant, content: '{{ nodes.work." + tc.reads + " }}'}\nedges:\n- from: work\n  default: say\n"))
			require.NoError(t, err)
			result := StaticAnalysis(wf, nil)
			if tc.want == "" {
				assert.False(t, result.HasErrors(), "%v", result.Errors())
				return
			}
			assert.Contains(t, fmt.Sprint(result.Errors()), tc.want)
		})
	}
}
