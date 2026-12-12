// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
)

// vuln-patch's new-vulnerability trigger (reliant_cloud/vulnerability.found)
// decides in plain CEL which new findings start a run: only fixable ones, at
// or above the activation's min_severity, of the forge projects it follows.
// Run through celeval.DryRunTrigger and the routing gate, as the autopilot
// pack's are (autopilot_triggers_test.go), so what they show is what a real
// firing does.

func vulnEvent(project, env, severity string, fixable bool) (map[string]any, map[string]string) {
	attrs := map[string]string{
		"project": project, "environment": env, "environment_id": "env-" + env, "advisory_id": "CVE-2026-0001",
		"severity": severity, "kev": "false", "fixable": map[bool]string{true: "true", false: "false"}[fixable],
	}
	attrAny := map[string]any{}
	for k, v := range attrs {
		attrAny[k] = v
	}
	return map[string]any{
		"event":      "vulnerability.found",
		"attributes": attrAny,
		"data": map[string]any{
			"project": project, "environment": env, "environment_id": "env-" + env, "advisory_id": "CVE-2026-0001",
			"severity": severity, "kev": false, "fixable": fixable,
		},
	}, attrs
}

func TestVulnPatchActivationRejectsTwoProjects(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "vuln-patch")
	wt := triggerNamed(t, wf, "new-vulnerability")
	issues := validation.ValidateActivationParams(wf.GetInputs(), wt.GetInputs(), map[string]any{
		"forge_projects": []any{"shop", "blog"},
	})
	require.Len(t, issues, 1)
	assert.Equal(t, "forge_projects", issues[0].Input)
	assert.Contains(t, issues[0].Message, "at most 1")
	for _, project := range []string{"shop", "blog"} {
		assert.Empty(t, validation.ValidateActivationParams(wf.GetInputs(), wt.GetInputs(), map[string]any{
			"forge_projects": []any{project}, "project": project,
		}))
	}
}

func TestVulnPatchPRMarkerScopesProjectsSharingRepoAndEnv(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, "vuln-patch.yaml")
	lookup := mapAt(t, nodeByID(t, doc, "open_prs"), "with")["marker"].(string)
	body := mapAt(t, nodeByID(t, doc, "pr"), "with")["body"].(string)
	// Render the emitted marker separately from the rest of the PR's summary.
	start := strings.Index(body, "<sub>vuln-patch:")
	require.NotEqual(t, -1, start)
	emitted := strings.TrimSpace(body[start:])
	markers := map[string]string{}
	for _, project := range []string{"", "shop", "blog"} {
		ctx := &wfcel.EdgeEvalContext{Inputs: map[string]any{"project": project, "env": "prod"}}
		marker, err := wfcel.EvaluateTemplate(lookup, ctx)
		require.NoError(t, err)
		prMarker, err := wfcel.EvaluateTemplate(emitted, ctx)
		require.NoError(t, err)
		assert.Equal(t, marker, prMarker, "lookup must match the marker emitted for this project")
		markers[project] = marker.(string)
	}
	assert.NotEqual(t, markers["shop"], markers["blog"], "shop's open prod PR must not suppress blog's prod findings in the same repository")
	assert.NotEqual(t, markers[""], markers["shop"])
}

var rescanSender = map[string]any{"kind": "webhook", "id": "reliant_cloud", "display_name": "Reliant Cloud vulnerability rescan", "verified": true}

func TestVulnPatchTrigger_FixableAtOrAboveTheFloorStartsAPatch(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "vuln-patch")
	params := map[string]any{"forge_projects": []any{"shop"}, "min_severity": "high"}

	payload, _ := vulnEvent("shop", "prod", "high", true)
	run := fire(t, wf, "new-vulnerability", payload, rescanSender, params)
	require.True(t, matched(t, run))
	require.Empty(t, run.InputErrors)
	assert.Equal(t, "prod", run.Inputs["env"])
	assert.Equal(t, []any{"CVE-2026-0001"}, run.Inputs["advisories"])
	assert.Equal(t, true, run.Inputs["skip_if_open"], "a triggered run never opens a second PR beside an open one")

	critical, _ := vulnEvent("shop", "prod", "critical", true)
	assert.True(t, matched(t, fire(t, wf, "new-vulnerability", critical, rescanSender, params)))
}

func TestVulnPatchTrigger_UnfixableOrBelowTheFloorStartsNothing(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "vuln-patch")
	params := map[string]any{"forge_projects": []any{"shop"}, "min_severity": "high"}

	noFix, _ := vulnEvent("shop", "prod", "critical", false)
	assert.False(t, matched(t, fire(t, wf, "new-vulnerability", noFix, rescanSender, params)), "a finding with no fix has nothing to patch")
	medium, _ := vulnEvent("shop", "prod", "medium", true)
	assert.False(t, matched(t, fire(t, wf, "new-vulnerability", medium, rescanSender, params)), "below min_severity")

	// The floor is the activation's; its default is high.
	assert.True(t, matched(t, fire(t, wf, "new-vulnerability", medium, rescanSender, map[string]any{"forge_projects": []any{"shop"}, "min_severity": "medium"})))
	assert.False(t, matched(t, fire(t, wf, "new-vulnerability", medium, rescanSender, map[string]any{"forge_projects": []any{"shop"}})))

	// A severity nobody rated passes the floor (it is not a low one).
	unknown, _ := vulnEvent("shop", "prod", "unknown", true)
	assert.True(t, matched(t, fire(t, wf, "new-vulnerability", unknown, rescanSender, params)))
}

func TestVulnPatchTrigger_ScopeIsTheFollowedProjects(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "vuln-patch")
	params := map[string]any{"forge_projects": []any{"shop"}}
	_, shop := vulnEvent("shop", "prod", "high", true)
	_, blog := vulnEvent("blog", "prod", "high", true)

	assert.True(t, routed(t, wf, "new-vulnerability", params, "vulnerability.found", shop))
	assert.False(t, routed(t, wf, "new-vulnerability", params, "vulnerability.found", blog), "a project the activation does not follow")
	assert.False(t, routed(t, wf, "new-vulnerability", map[string]any{"forge_projects": []any{}}, "vulnerability.found", shop),
		"following no project admits nothing, never everything")
}
