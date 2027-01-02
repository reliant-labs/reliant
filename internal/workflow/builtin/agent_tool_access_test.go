// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// findCallLLMToolsConfig returns the tools_config of the first call_llm node,
// looking inside inline sub-workflows and loops.
func findCallLLMToolsConfig(t *testing.T, wf *reliantv1.Workflow) *reliantv1.ToolsConfig {
	t.Helper()

	var walk func(nodes []*reliantv1.Node) *reliantv1.ToolsConfig
	walk = func(nodes []*reliantv1.Node) *reliantv1.ToolsConfig {
		for _, node := range nodes {
			if args := node.GetCallLlm(); args != nil && args.GetToolsConfig() != nil {
				return args.GetToolsConfig()
			}
			if args := node.GetWorkflow(); args != nil && args.GetInline() != nil {
				if tc := walk(args.GetInline().GetNodes()); tc != nil {
					return tc
				}
			}
			if args := node.GetLoop(); args != nil && args.GetInline() != nil {
				if tc := walk(args.GetInline().GetNodes()); tc != nil {
					return tc
				}
			}
		}
		return nil
	}

	tc := walk(wf.GetNodes())
	require.NotNil(t, tc, "expected a call_llm node with a tools_config")
	return tc
}

func loadBuiltin(t *testing.T, name string) *reliantv1.Workflow {
	t.Helper()
	data, err := builtin.BuiltinWorkflowsFS.ReadFile(name)
	require.NoError(t, err)
	wf, err := wfyaml.ParseWorkflow(data)
	require.NoError(t, err)
	return wf
}

// TestBuiltinAgentCanLoadAnyTool is the end-to-end guard for a regression that
// shipped: the default coding agent must be able to reach generate_image.
//
// generate_image is deliberately not in tag:coding:default — it spends real money on a
// provider the user may not have configured — and no builtin or preset names it
// anywhere, so load_tool is its only route. Enforcing the preloaded bundle at
// the load site closed that route and broke a shipped feature.
//
// This reads the REAL builtin rather than a synthetic filter, because the bug
// was not in the enforcement logic in isolation — it was in what the shipped
// workflow amounted to once that logic applied to it. A unit test on the
// enforcement alone passed the whole time.
func TestBuiltinAgentCanLoadAnyTool(t *testing.T) {
	t.Parallel()

	tc := findCallLLMToolsConfig(t, loadBuiltin(t, "agent.yaml"))

	require.NotNil(t, tc.GetLoadableTools(),
		"builtin://agent must declare loadable_tools so the intent is visible, not inferred")
	assert.Contains(t, tc.GetLoadableTools().GetExpr(), "['*']",
		"the non-plan coding agent must load any tool; generate_image has no other route")
	assert.Contains(t, tc.GetLoadableTools().GetExpr(), "inputs.mode == 'plan'")
}

// TestBuiltinAgentPreloadsTheDefaultBundle pins the other half: widening what is
// loadable must not quietly widen what the model is HANDED. The starting bundle
// is what shapes the agent's behaviour, and it stays focused.
func TestBuiltinAgentPreloadsTheDefaultBundle(t *testing.T) {
	t.Parallel()

	tc := findCallLLMToolsConfig(t, loadBuiltin(t, "agent.yaml"))

	require.NotNil(t, tc.GetPreloadedTools(), "builtin://agent must declare preloaded_tools")
	assert.Contains(t, tc.GetPreloadedTools().GetExpr(), "inputs.tools",
		"the non-plan branch must still come from inputs.tools, which defaults to tag:coding:default")
}

// TestAssistantBuiltinsDeclareLoadable keeps the fix from decaying. Every
// agentic builtin needs the wildcard; a new one that forgets it silently loses
// access to every tool outside its starting bundle, which is precisely the
// failure this replaced.
func TestGeneralAssistantOrchestrationPolicy(t *testing.T) {
	tc := findCallLLMToolsConfig(t, loadBuiltin(t, "agent.yaml"))
	assert.Equal(t, tools.PermissionOrchestrator, model.CelStringValue(tc.GetPermission()))
	structured := findCallLLMToolsConfig(t, loadBuiltin(t, "structured-agent.yaml"))
	assert.Equal(t, tools.PermissionMutating, model.CelStringValue(structured.GetPermission()), "do not promote other defaults")
	assert.Contains(t, tc.GetPreloadedTools().GetExpr(), "['tag:coding:plan', 'tag:shell']")
	assert.Equal(t, "{{inputs.mode == 'plan' ? ['tag:coding:plan', 'tag:shell', 'list_work', 'get_work_task', 'list_work_goals'] : ['*']}}", tc.GetLoadableTools().GetExpr())
	plan := tools.ResolveCapabilities(tools.CapabilityInputs{Permission: model.CelStringValue(tc.GetPermission()), Access: tools.ResolveToolAccess([]string{"tag:coding:plan", "tag:shell"}, []string{"tag:coding:plan", "tag:shell", "list_work", "get_work_task", "list_work_goals"}, nil)})
	assert.False(t, plan.Offers(tools.ToolFireTrigger))
	assert.False(t, plan.CanLoad(tools.ToolFireTrigger), "plan mode must not load standing-work tools")
}

func TestAssistantBuiltinsDeclareLoadable(t *testing.T) {
	t.Parallel()

	tc := findCallLLMToolsConfig(t, loadBuiltin(t, "agent.yaml"))
	require.NotNil(t, tc.GetLoadableTools(), "agent.yaml must declare loadable_tools")
	assert.Contains(t, tc.GetLoadableTools().GetExpr(), "['*']")

	access := structuredAgentAccess(t, map[string]any{"tools": []any{"view"}})
	assert.True(t, access.LoadableAll, "structured-agent is an assistant and must reach past its starting bundle")
}

// A caller of structured-agent can hold it to exactly the tools it names, or
// to a set of its own; one that says nothing keeps "*" (above).
func TestStructuredAgentLoadableToolsAreTheCallers(t *testing.T) {
	t.Parallel()

	only := tools.ResolveCapabilities(tools.CapabilityInputs{Permission: tools.PermissionMutating,
		Access: structuredAgentAccess(t, map[string]any{"tools": []any{"view"}, "loadable_tools": []any{}})})
	assert.True(t, only.Offers("view"))
	assert.False(t, only.Offers(tools.ToolLoadTool), "nothing is loadable, so load_tool is not offered")
	assert.False(t, only.CanLoad(tools.ShellToolName))

	some := tools.ResolveCapabilities(tools.CapabilityInputs{Permission: tools.PermissionMutating,
		Access: structuredAgentAccess(t, map[string]any{"tools": []any{"view"}, "loadable_tools": []any{"edit"}})})
	assert.True(t, some.CanLoad("edit"))
	assert.False(t, some.CanLoad(tools.ShellToolName))
}

// structuredAgentAccess is the tool access of structured-agent's model call
// for a caller's inputs, resolved as the runtime does: its defaults applied,
// then the node's templates evaluated.
func structuredAgentAccess(t *testing.T, inputs map[string]any) tools.ToolAccess {
	t.Helper()
	wf := loadBuiltin(t, "structured-agent.yaml")
	node := &reliantv1.Node{Id: "call_llm", Type: model.NodeTypeCallLLM,
		Args: &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{ToolsConfig: findCallLLMToolsConfig(t, wf)}}}
	resolved, err := runtime.EvaluateNodeConfig(node, nil, "wf", "structured-agent", runtime.ApplyDefaultsForRuntime(inputs, wf.GetInputs()), nil, nil, nil)
	require.NoError(t, err)
	tc := resolved.GetCallLlm().GetToolsConfig()
	return tools.ResolveToolAccess(model.CelStringListValue(tc.GetPreloadedTools()), model.CelStringListValue(tc.GetLoadableTools()), nil)
}
