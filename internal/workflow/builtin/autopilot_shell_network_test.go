// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// shellNetwork is what every process below an agent's reach is bound to.
const shellNetwork = "{{ inputs.shell_network }}"

// nodesWithoutAgentProcesses are the node types that start no process an
// agent's text or code decides, and why. A type in neither this map nor the
// switch below fails the test.
var nodesWithoutAgentProcesses = map[string]string{
	model.NodeTypeCompute:        "evaluates CEL in the engine",
	model.NodeTypeSaveMessage:    "writes a message",
	model.NodeTypeApproval:       "asks a person",
	model.NodeTypeCompact:        "one model call",
	model.NodeTypeAction:         "an integration call from the server",
	model.NodeTypeCreateWorktree: "the daemon's own git, before the agent starts",
	model.NodeTypeGitPublish:     "the daemon's own git, without the repository's hooks and helpers; it pushes, so it needs the network",
	model.NodeTypeExecuteTools:   "runs the tools its call_llm offered, checked there",
}

// runsWithTheNetwork are the run nodes that keep the network, by file and id:
// fixed commands that run nothing an agent wrote.
var runsWithTheNetwork = map[string]string{
	"autopilot-investigate-issue/platform_comment": "comments on the platform issue; the investigator cannot edit the checkout",
	"autopilot-issue-context/locate":               "finds the checkout before the agent starts",
	"autopilot-issue-context/issue":                "reads telemetry before the agent starts",
	"autopilot-issue-context/trace":                "reads telemetry before the agent starts",
	"autopilot-issue-context/release_show":         "reads telemetry before the agent starts",
	"autopilot-issue-context/blast":                "reads telemetry before the agent starts",
	"autopilot-lease-acquire/settle":               "sleeps",
	"autopilot-oncall/runbooks":                    "reads runbook pages before the agent starts",
	"autopilot-oncall/runbook_show":                "reads runbook pages before the agent starts",
	"autopilot-oncall/ai_evidence":                 "reads telemetry before the agent starts",
	"autopilot-oncall/ai_transcripts":              "reads telemetry before the agent starts",
}

// toolsWithoutProcesses are the tools these agents have that start no process.
// Any other is the shell, or one tools.StartsCommands names, which follows the
// shell's binding.
var toolsWithoutProcesses = map[string]bool{
	tools.ToolView: true, tools.ToolEdit: true, tools.ToolWrite: true, tools.ToolFindReplace: true, tools.ToolSkill: true,
	tools.ToolShellOutput: true, tools.ToolShellWait: true, tools.ToolShellList: true, tools.ToolShellKill: true,
	"github__code_search": true, "github__repo_get_content": true, "github__issue_get": true,
}

// With shell_network none, nothing the agents of these workflows write or ask
// for runs with a network: not their shell, not a tool that starts commands
// itself, and not the gate that runs their tests. A node type, a run node or a
// tool this test does not know fails it.
func TestAutopilotShellNetwork_CoversEveryProcess(t *testing.T) {
	t.Parallel()
	seen, runs, agents := map[string]bool{}, 0, 0
	var walkFile func(name string)
	var walkNodes func(name string, scope map[string]any)
	walkNodes = func(name string, scope map[string]any) {
		nodes, _ := scope["nodes"].([]any)
		sequence, _ := scope["sequence"].([]any)
		for _, raw := range append(append([]any{}, nodes...), sequence...) {
			node := raw.(map[string]any)
			at := name + "/" + node["id"].(string)
			args, _ := node["args"].(map[string]any)
			if inline, ok := node["inline"].(map[string]any); ok {
				walkNodes(name, inline)
			}
			switch kind := node["type"].(string); kind {
			case model.NodeTypeLoop:
			case model.NodeTypeWorkflow:
				ref, ok := strings.CutPrefix(node["ref"].(string), "builtin://")
				require.True(t, ok, "%s: %v is not a builtin this test can read", at, node["ref"])
				if ref == "autopilot-agent" {
					agents++
					shell := mapAt(t, mapAt(t, args, "tool_params"), "shell")
					assert.Equal(t, "none", shell["credentials"], at)
					assert.Equal(t, shellNetwork, shell["network"], at)
					for _, tool := range args["tools"].([]any) {
						name := tool.(string)
						assert.True(t, name == tools.ShellToolName || tools.StartsCommands(name) || toolsWithoutProcesses[name],
							"%s offers %s: say whether it starts processes, and hold it to the shell's network if it does", at, name)
					}
				}
				if ref == "autopilot-issue-worker" {
					assert.Equal(t, shellNetwork, args["shell_network"], "%s hands its setting on", at)
				}
				walkFile(ref)
			case model.NodeTypeRun:
				if runsWithTheNetwork[at] != "" {
					assert.NotContains(t, args, "network", "%s is listed as keeping the network", at)
					continue
				}
				runs++
				assert.Equal(t, "none", args["credentials"], at)
				assert.Equal(t, shellNetwork, args["network"], at)
			case model.NodeTypeCallLLM:
				assert.Equal(t, "autopilot-agent", name, "%s: an agent outside the shared loop", at)
				assert.Equal(t, []any{}, mapAt(t, args, "tools_config")["loadable_tools"], "%s: nothing is loadable", at)
			case model.NodeTypeInvokeTool:
				assert.False(t, tools.NeedsMachine(node["tool"].(string)), "%s runs %v on the machine", at, node["tool"])
			default:
				assert.NotEmpty(t, nodesWithoutAgentProcesses[kind], "%s: node type %s is not classified", at, kind)
			}
		}
	}
	walkFile = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		doc := loadWorkflowYAML(t, name+".yaml")
		walkNodes(name, doc)
		for _, hook := range []string{"on_failure", "finally"} {
			if scope, ok := doc[hook].(map[string]any); ok {
				walkNodes(name, scope)
			}
		}
	}
	for _, name := range []string{"autopilot-issue-worker", "autopilot-investigate-issue", "autopilot-oncall"} {
		walkFile(name)
		input := mapAt(t, mapAt(t, loadWorkflowYAML(t, name+".yaml"), "inputs"), "shell_network")
		assert.Equal(t, "inherit", input["default"], "%s: nothing changes unless it is set", name)
		assert.Equal(t, []any{"inherit", "none"}, input["enum"], name)
	}
	assert.Equal(t, 4, agents)
	assert.Equal(t, 5, runs, "the worker's checkout and two gates, the investigator's and on-call's checkout")
}
