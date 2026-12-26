// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The built-ins that keep state of their own declare their memory namespace
// (MEMORY_DESIGN.md §3.6; dev-docs/design/assistant/memory.md, "Workflow
// state"); the rest stay on general, the default, because a namespace of
// their own would hold nothing.
func TestBuiltinMemoryNamespaces(t *testing.T) {
	t.Parallel()
	for file, ns := range map[string]string{
		dailyBriefFile: "routine",
		// The PR-review family: what reviewers here insist on, recurring findings.
		"autopilot-pr-review.yaml":        "pr-review",
		"autopilot-review-responder.yaml": "pr-review",
		"review-agent.yaml":               "pr-review",
		"pipeline-pr.yaml":                "pr-review",
		"pipeline-pr-fix.yaml":            "pr-review",
		// No model and no memory step: nothing to file.
		"pipeline-pr-sweep.yaml": "",
		// The rest of the Autopilot pack learns into runbook pages and GitHub,
		// never into memory, and its agents hold no memory tool.
		"autopilot-oncall.yaml":          "",
		"autopilot-runbook-ingest.yaml":  "",
		"autopilot-runbook-upkeep.yaml":  "",
		"autopilot-security-review.yaml": "",
		"autopilot-issue-worker.yaml":    "",
	} {
		wf, err := parseBuiltin(file)
		require.NoError(t, err, file)
		assert.Equal(t, ns, wf.GetMemory().GetNamespace(), file)
		assert.Empty(t, wf.GetMemory().GetRead(), file)
		assert.Empty(t, wf.GetMemory().GetWrite(), file)
	}
}
