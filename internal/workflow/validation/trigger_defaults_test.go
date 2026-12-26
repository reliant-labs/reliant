// Copyright (c) 2026 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func TestEnabledByDefaultRules(t *testing.T) {
	const on = "\n  - name: daily\n    enabled_by_default: true\n    acting_identity: owner\n"
	schedule := on + "    schedule: {cron: \"0 8 * * 1-5\", timezone: owner}\n    prompt: go\n"

	builtin := &ValidationOptions{CanonicalWorkflowRef: "builtin://digest"}
	wf := triggerWorkflow(t, schedule)
	result := StaticAnalysisWithOptions(wf, builtin)
	assert.Empty(t, triggerFindings(result, SeverityError))
	assert.Empty(t, triggerFindings(result, SeverityWarning))
	assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER, wf.GetTriggers()[0].GetActingIdentity())

	// A fork keeps the line: it says it does nothing there, and still saves.
	fork := StaticAnalysisWithOptions(wf, &ValidationOptions{CanonicalWorkflowRef: "project://digest"})
	assert.Empty(t, triggerFindings(fork, SeverityError))
	requireTriggerFinding(t, fork, SeverityWarning, "daily", "ships with Reliant")

	requireTriggerFinding(t, StaticAnalysisWithOptions(triggerWorkflow(t, on+"    webhook: {}\n"), builtin),
		SeverityError, "daily", "only a schedule")

	needs, err := wfyaml.ParseWorkflow([]byte("name: d\ninputs:\n  repo: {type: string, required: true}\nentry: [a]\nnodes:\n" +
		"  - {id: a, type: save_message, args: {role: assistant, content: x}}\ntriggers:" + schedule))
	require.NoError(t, err)
	requireTriggerFinding(t, StaticAnalysisWithOptions(needs, builtin), SeverityError, "daily", "repo", "no default")
}
