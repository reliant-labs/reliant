// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// Without a network the agent is told so, and that something missing ends the
// attempt instead of changing a dependency. A retry is told the same, and with
// the network nothing is added to the prompt.
func TestIssueWorkerPrompt_SaysThereIsNoNetwork(t *testing.T) {
	t.Parallel()
	wf := loadWorkflowYAML(t, "autopilot-issue-worker.yaml")
	const rule = "\n- Your commands have no network, on purpose. If a Go module, an npm package or anything else that the fix or its check needs is not on this machine, " +
		"do not replace or change a dependency to get around it: revert your edits and submit outcome blocked, with `missing` naming what is not there."

	for _, node := range []string{"agent", "agent_retry"} {
		prompt := mapAt(t, nodeByID(t, wf, node), "args")["system_prompt"].(string)
		render := func(network string) string {
			v, err := wfcel.EvaluateTemplate(prompt, &wfcel.EdgeEvalContext{Inputs: map[string]any{"allow_deploy_config": false, "shell_network": network}})
			require.NoError(t, err)
			return v.(string)
		}
		none, inherit := render("none"), render("inherit")
		require.Equal(t, 1, strings.Count(none, rule), node)
		assert.Equal(t, inherit, strings.Replace(none, rule, "", 1), "%s: the rule is the only difference", node)
		assert.NotContains(t, inherit, "network", node)
	}
}

// The default gate exits 0 when no Go file changed, having checked nothing. The
// pull request says that, and says passed only where the gate ran something.
func TestIssueWorkerPullRequest_SaysWhenTheGateRanNothing(t *testing.T) {
	t.Parallel()
	wf := loadWorkflowYAML(t, "autopilot-issue-worker.yaml")
	gate := mapAt(t, mapAt(t, wf, "inputs"), "gate_command")["default"].(string)

	repo := t.TempDir()
	git := exec.Command("git", "init", "-q", repo)
	require.NoError(t, git.Run())
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("changed\n"), 0o600))
	cmd := exec.Command("bash", "-c", gate)
	cmd.Dir = repo
	nothing, err := cmd.Output()
	require.NoError(t, err)

	empty := mapAt(t, nodeByID(t, wf, "pick"), "outputs")["gate_empty"].(string)
	body := mapAt(t, nodeByID(t, wf, "pr"), "with")["body"].(string)
	render := func(nodes map[string]any) string {
		v, err := wfcel.EvaluateTemplate(empty, &wfcel.EdgeEvalContext{Nodes: nodes})
		require.NoError(t, err)
		nodes["pick"] = map[string]any{"gate_empty": v, "result": map[string]any{"summary": "Fixed."}}
		nodes["publish"] = map[string]any{"files_changed": 1, "insertions": 2, "deletions": 3}
		out, err := wfcel.EvaluateTemplate(body, &wfcel.EdgeEvalContext{Inputs: map[string]any{"issue_number": 7}, Nodes: nodes})
		require.NoError(t, err)
		return out.(string)
	}
	said := func(stdout string) map[string]any { return map[string]any{"exit_code": 0, "stdout": stdout} }

	const noTests, passed = "Fast gate: **no tests ran**, because no Go files changed (1 files, +2 -3).", "Fast gate: **passed** (1 files, +2 -3)."
	assert.Contains(t, render(map[string]any{"gate": said(string(nothing))}), noTests)
	assert.Contains(t, render(map[string]any{"gate": said("--- FAIL: TestX\n"), "gate_retry": said(string(nothing))}), noTests)
	assert.Contains(t, render(map[string]any{"gate": said("ok  \tpkg\t0.1s\n")}), passed)
	assert.Contains(t, render(map[string]any{"gate": said(string(nothing)), "gate_retry": said("ok  \tpkg\t0.1s\n")}), passed)
}
