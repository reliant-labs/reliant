// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/validation"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A mistyped cap on an agent step is refused: ignored, it would leave the
// agent with no limit.
func TestAgentStepRefusesAMistypedCap(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]string{
		"{max_cost_usd: 2.5, max_minutes: 5, max_tool_calls: 40}": "",
		"{max_cost: 5}":           "unknown input(s): max_cost",
		"{budget: {max_cost: 5}}": "unknown input(s): budget",
		"{max_cost_usd: five}":    "max_cost_usd",
		"{max_minutes: -2}":       "max_minutes",
		"{max_tool_calls: 2.5}":   "max_tool_calls",
	} {
		wf, err := wfyaml.ParseWorkflow([]byte("name: capped\nentry: [fix]\nnodes:\n- id: fix\n  type: workflow\n  ref: builtin://agent\n  args: " + args + "\n"))
		require.NoError(t, err, args)
		result := validation.StaticAnalysis(wf, builtinLoader)
		if want == "" {
			assert.False(t, result.HasErrors(), "%s: %v", args, result.Errors())
			continue
		}
		assert.Contains(t, fmt.Sprint(result.Errors()), want, args)
	}
}
