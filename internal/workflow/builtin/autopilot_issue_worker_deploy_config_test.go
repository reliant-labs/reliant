// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// The issue worker refuses deploy configuration unless its activation allows
// it, and allowing it opens nothing else: secrets, CI, clusters, access and
// deletion switches stay refused. A retry gets the same rules.
func TestIssueWorkerPrompt_DeployConfigIsOptIn(t *testing.T) {
	t.Parallel()
	wf := loadWorkflowYAML(t, "autopilot-issue-worker.yaml")
	assert.Equal(t, false, mapAt(t, mapAt(t, wf, "inputs"), "allow_deploy_config")["default"])

	for _, node := range []string{"agent", "agent_retry"} {
		prompt := mapAt(t, nodeByID(t, wf, node), "args")["system_prompt"].(string)
		render := func(allow bool) string {
			v, err := wfcel.EvaluateTemplate(prompt, &wfcel.EdgeEvalContext{Inputs: map[string]any{"allow_deploy_config": allow, "shell_network": "inherit"}})
			require.NoError(t, err)
			return v.(string)
		}

		off := render(false)
		assert.Contains(t, off, "CI (.github/), deploy configuration (deploy/, KCL, Helm, clusters), releases or version pins")
		assert.NotContains(t, off, "is allowed here")

		on := render(true)
		assert.Contains(t, on, "Editing deploy configuration files (deploy/, KCL, Helm values, alert rules) is allowed here")
		for _, refused := range []string{
			"secrets or credentials", "CI (.github/)", "clusters or deploy commands", "who may read or write what",
			"a switch that starts deleting data", "releases or version pins", "branch protection", "or other repositories",
		} {
			assert.Contains(t, on, refused)
		}
	}
}
