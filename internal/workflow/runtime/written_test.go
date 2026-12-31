// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func TestSetRootWrittenInputs(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		loaded  LoadedWorkflow
		inputs  map[string]interface{}
		written bool
		marked  bool
	}{
		{name: "no end user", loaded: LoadedWorkflow{}},
		{name: "started by the app", loaded: LoadedWorkflow{EndUserID: "eu", EndUserInputs: types.EndUserInputsFromApp}, written: true, marked: true},
		{name: "started from an end user's run", loaded: LoadedWorkflow{EndUserInputs: types.EndUserInputsFromElsewhere}, marked: true},
		{name: "started by a run", loaded: LoadedWorkflow{EndUserID: "eu", EndUserInputs: types.EndUserInputsFromElsewhere}, marked: true},
		{name: "a load that does not say", loaded: LoadedWorkflow{EndUserID: "eu"}, marked: true},
		{name: "an unattended run", loaded: LoadedWorkflow{EndUserID: "eu", EndUserInputs: types.EndUserInputsFromApp}, inputs: map[string]interface{}{InputKeyUnattended: true}, marked: true},
	} {
		inputs := map[string]interface{}{"repo": "acme/web"}
		for k, v := range c.inputs {
			inputs[k] = v
		}
		setRootWrittenInputs(inputs, &c.loaded)
		assert.Equal(t, c.marked, isEndUserRun(inputs), c.name)
		assert.Equal(t, c.written, writtenInputs(inputs)("repo"), c.name)
	}
}

// What the runtime puts beside the inputs is never written, whatever the run's
// inputs are.
func TestWrittenInputs_NotWhatTheRuntimeAdds(t *testing.T) {
	t.Parallel()

	written := writtenInputs(map[string]interface{}{InputKeyWrittenInputs: writtenAll})
	assert.True(t, written("repo"))
	for _, field := range []string{"iter", "loop", "__trigger", "chat_id", "unattended", InputKeyWrittenInputs} {
		assert.False(t, written(field), field)
	}
}

func TestSetChildWrittenInputs(t *testing.T) {
	t.Parallel()

	parent := map[string]interface{}{
		InputKeyWrittenInputs: []interface{}{"repo"},
		"repo":                "acme/web",
		"found":               "other/repo",
	}
	declared := map[string]*reliantv1.Input{"defaulted": {}, "preset": {}, "from_arg": {}, "from_found": {}, "repo": {}, "found": {}}
	child := map[string]interface{}{}
	setChildWrittenInputs(parent, child, childInputSources{
		ref: "builtin://agent",
		args: map[string]*structpb.Value{
			"from_arg":   structpb.NewStringValue("{{ inputs.repo }}"),
			"from_found": structpb.NewStringValue("{{ inputs.found }}"),
		},
		passthrough: []string{"repo", "found"},
		fromPresets: map[string]bool{"preset": true},
		declared:    declared,
	})
	written := writtenInputs(child)
	for _, name := range []string{"defaulted", "from_arg", "repo"} {
		assert.True(t, written(name), name)
	}
	for _, name := range []string{"preset", "from_found", "found", "undeclared"} {
		assert.False(t, written(name), name)
	}

	for name, from := range map[string]struct {
		parent map[string]interface{}
		child  map[string]interface{}
		ref    string
	}{
		"a workflow named at run time": {parent: parent, child: map[string]interface{}{}, ref: "{{ nodes.pick.name }}"},
		"under one":                    {parent: map[string]interface{}{InputKeyWrittenInputs: writtenNothing}, child: map[string]interface{}{}},
		"a sub-agent's":                {parent: parent, child: map[string]interface{}{InputKeyWrittenInputs: writtenNothing}},
	} {
		setChildWrittenInputs(from.parent, from.child, childInputSources{ref: from.ref, declared: declared})
		assert.Equal(t, writtenNothing, from.child[InputKeyWrittenInputs], name)
	}

	// A run with no end user is not marked.
	plain := map[string]interface{}{}
	setChildWrittenInputs(map[string]interface{}{"repo": "x"}, plain, childInputSources{declared: declared})
	assert.Empty(t, plain)
}

// writtenNode parses a one-node workflow, so the node is what an author writes.
func writtenNode(t *testing.T, node string) *reliantv1.Node {
	t.Helper()
	wf, err := ParseWorkflowProtoBytesNoValidation([]byte("name: w\nentry: [n]\nnodes:\n  - id: n\n" + node))
	require.NoError(t, err)
	require.Len(t, wf.GetNodes(), 1)
	return wf.GetNodes()[0]
}

func TestWrittenStepConfig(t *testing.T) {
	t.Parallel()

	inputs := map[string]interface{}{InputKeyWrittenInputs: []interface{}{"repo"}, "repo": "acme/web", "found": "x/y"}
	node := writtenNode(t, `    type: action
    uses: github/issue.create@1
    with:
      owner: acme
      repo: "{{ inputs.repo }}"
      title: "{{ inputs.found }}"
      labels: ["a", "{{ nodes.n.label }}"]
`)
	args := node.GetAction()
	out := writtenStepConfig(args.GetUses(), args.GetWith(), writtenInputs(inputs))
	assert.True(t, out.Call)
	assert.Equal(t, []string{"labels", "title"}, out.Unwritten)

	node = writtenNode(t, `    type: invoke_tool
    tool: "{{ nodes.pick.tool }}"
    params:
      url: https://example.com
`)
	invoke := node.GetInvokeTool()
	out = writtenStepConfig(invoke.GetTool(), invoke.GetParams(), writtenInputs(inputs))
	assert.False(t, out.Call, "a tool another step chose")
	assert.Empty(t, out.Unwritten)
}

func TestWrittenAgentConfig(t *testing.T) {
	t.Parallel()

	inputs := map[string]interface{}{
		InputKeyWrittenInputs: []interface{}{"tools", "repo"},
		"tools":               []interface{}{"notify"},
		"repo":                "web",
		"found":               "acme",
	}
	for name, c := range map[string]struct {
		node   string
		tools  []string
		params map[string][]string
	}{
		"literal names and bindings": {
			node: `    type: call_llm
    args:
      tools_config:
        preloaded_tools: [notify, github__issue_create]
        tools:
          github__issue_create:
            owner: acme
            repo: "{{ inputs.repo }}"
`,
			tools:  []string{"notify", "github__issue_create"},
			params: map[string][]string{"github__issue_create": {"owner", "repo"}},
		},
		"a binding from a value the run produced": {
			node: `    type: call_llm
    args:
      tools_config:
        preloaded_tools: [github__issue_create]
        tools:
          github__issue_create:
            owner: "{{ inputs.found }}"
            repo: web
`,
			tools:  []string{"github__issue_create"},
			params: map[string][]string{"github__issue_create": {"repo"}},
		},
		"a list another step produced": {
			node: `    type: call_llm
    args:
      tools_config:
        preloaded_tools: "{{ nodes.plan.tools }}"
        loadable_tools: [notify]
`,
			tools: []string{"notify"},
		},
		"a list the app sent": {
			node: `    type: call_llm
    args:
      tools_config:
        preloaded_tools: "{{ inputs.tools }}"
`,
			tools: []string{"notify"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			node := writtenNode(t, c.node)
			resolved, err := EvaluateNodeConfig(node, map[string]interface{}{
				"plan": map[string]interface{}{"tools": []interface{}{"github__issue_create"}},
			}, "wf", "w", inputs, nil, nil, nil)
			require.NoError(t, err)
			out := writtenAgentConfig(node.GetCallLlm(), resolved.GetCallLlm(), writtenInputs(inputs))
			assert.Equal(t, c.tools, out.Tools)
			assert.Equal(t, c.params, out.Params)
		})
	}
}

// A sub-agent's workflow and inputs are the spawn's choice, so nothing in one
// counts as written.
func TestBuildSpawnChildInputs_MarksAnEndUsersSubAgent(t *testing.T) {
	t.Parallel()

	child := buildSpawnChildInputs(map[string]interface{}{InputKeyWrittenInputs: writtenAll})
	assert.Equal(t, writtenNothing, child[InputKeyWrittenInputs])
	assert.NotContains(t, buildSpawnChildInputs(map[string]interface{}{"mode": "auto"}), InputKeyWrittenInputs)
}

// An input update sent to a live run never says which inputs are written.
func TestInputUpdate_CannotSetWhichInputsAreWritten(t *testing.T) {
	t.Parallel()

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("update_workflow_state", map[string]interface{}{InputKeyWrittenInputs: writtenAll, "mode": "plan"})
	}, time.Second)
	env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]interface{}, error) {
		inputs := map[string]interface{}{InputKeyWrittenInputs: []string{}, "mode": "auto"}
		done := workflow.NewChannel(ctx)
		setupInputUpdateHandler(ctx, inputs, &ChildWorkflowTracker{}, "wf", done)
		if err := workflow.Sleep(ctx, time.Minute); err != nil {
			return nil, err
		}
		done.Send(ctx, true)
		return inputs, nil
	})
	require.NoError(t, env.GetWorkflowError())
	var inputs map[string]interface{}
	require.NoError(t, env.GetWorkflowResult(&inputs))
	assert.Equal(t, "plan", inputs["mode"], "the update was applied")
	assert.False(t, writtenInputs(inputs)("mode"))
}

// A spawned sub-agent's nodes have written nothing, so it is given no tool of
// the named class, whatever its preset lists.
func TestWrittenConfig_ASubAgentsNodeWroteNothing(t *testing.T) {
	t.Parallel()

	node := writtenNode(t, `    type: call_llm
    args:
      tools_config:
        preloaded_tools: [notify]
`)
	inputs := map[string]interface{}{InputKeyWrittenInputs: writtenAll}
	root := &StepExecutor{workflowInputs: inputs}
	require.NotNil(t, root.writtenConfig(node, node))
	assert.Equal(t, []string{"notify"}, root.writtenConfig(node, node).Tools)

	spawned := &StepExecutor{workflowInputs: inputs, execContext: &ExecutionContext{SpawnDepth: 1}}
	assert.Nil(t, spawned.writtenConfig(node, node))
	chosen := &StepExecutor{workflowInputs: map[string]interface{}{InputKeyWrittenInputs: writtenNothing}}
	assert.Nil(t, chosen.writtenConfig(node, node))
}

// An app gives the built-in agent a write through its start inputs: the tool's
// name and where it writes. From a run that another run started, neither counts.
func TestWrittenConfig_TheBuiltinAgentTakesItsToolsFromTheAppsInputs(t *testing.T) {
	t.Parallel()

	raw, err := builtin.BuiltinWorkflowsFS.ReadFile("agent.yaml")
	require.NoError(t, err)
	wf, err := ParseWorkflowProtoBytesNoValidation(raw)
	require.NoError(t, err)
	var node *reliantv1.Node
	for _, n := range model.NodeInlineWorkflow(wf.GetNodes()[0]).GetNodes() {
		if model.NodeType(n) == model.NodeTypeCallLLM {
			node = n
		}
	}
	require.NotNil(t, node, "the agent loop's model call")

	for _, fromApp := range []bool{true, false} {
		inputs := map[string]interface{}{
			"mode":        "auto",
			"tools":       []interface{}{"github__issue_create"},
			"tool_params": map[string]interface{}{"github__issue_create": map[string]interface{}{"owner": "acme", "repo": "support"}},
		}
		inputs = ApplyDefaultsForRuntime(inputs, wf.GetInputs())
		inputs[InputKeyWrittenInputs] = []string{}
		if fromApp {
			inputs[InputKeyWrittenInputs] = writtenAll
		}

		resolved, err := EvaluateNodeConfig(node, map[string]interface{}{}, "wf", "agent", inputs,
			map[string]interface{}{"iteration": 0}, map[string]interface{}{}, nil)
		require.NoError(t, err)
		out := writtenAgentConfig(node.GetCallLlm(), resolved.GetCallLlm(), writtenInputs(inputs))
		if !fromApp {
			assert.Empty(t, out.Tools)
			assert.Empty(t, out.Params)
			continue
		}
		assert.Contains(t, out.Tools, "github__issue_create")
		assert.Equal(t, map[string][]string{"github__issue_create": {"owner", "repo"}}, out.Params)
	}
}

// A binding says whether its value was written, and whether it is empty.
func TestWrittenAgentConfig_EmptyAndProducedBindings(t *testing.T) {
	t.Parallel()

	inputs := map[string]interface{}{InputKeyWrittenInputs: []interface{}{"to"}, "to": []interface{}{"a@example.com"}}
	node := writtenNode(t, `    type: call_llm
    args:
      tools_config:
        preloaded_tools: [gmail__reply]
        tools:
          gmail__reply:
            to: "{{ inputs.to }}"
            cc: []
            bcc: ""
            replyAll: "{{ nodes.plan.all }}"
`)
	resolved, err := EvaluateNodeConfig(node, map[string]interface{}{
		"plan": map[string]interface{}{"all": true},
	}, "wf", "w", inputs, nil, nil, nil)
	require.NoError(t, err)
	out := writtenAgentConfig(node.GetCallLlm(), resolved.GetCallLlm(), writtenInputs(inputs))
	assert.Equal(t, map[string][]string{"gmail__reply": {"bcc", "cc", "to"}}, out.Params)
	assert.Equal(t, map[string][]string{"gmail__reply": {"bcc", "cc"}}, out.Empty)
	assert.Equal(t, map[string][]string{"gmail__reply": {"replyAll"}}, out.Produced)
}

// Which bindings hold the one value an end user's run has a parameter with.
func TestWrittenAgentConfig_OnlyValueBindings(t *testing.T) {
	t.Parallel()

	for binding, holds := range map[string]bool{
		`RAW`:                           true,
		`{one_of: [RAW]}`:               true,
		`USER_ENTERED`:                  false,
		`{one_of: [RAW, USER_ENTERED]}`: false,
		`{one_of: []}`:                  false,
	} {
		inputs := map[string]interface{}{InputKeyWrittenInputs: writtenAll}
		node := writtenNode(t, `    type: call_llm
    args:
      tools_config:
        preloaded_tools: [google_sheets__values_update]
        tools:
          google_sheets__values_update:
            spreadsheet_id: s
            value_input_option: `+binding+`
`)
		resolved, err := EvaluateNodeConfig(node, nil, "wf", "w", inputs, nil, nil, nil)
		require.NoError(t, err)
		out := writtenAgentConfig(node.GetCallLlm(), resolved.GetCallLlm(), writtenInputs(inputs))
		assert.Equal(t, holds, len(out.OnlyValue["google_sheets__values_update"]) == 1, binding)
	}
}

// A run that continues as a new one hands over no mark: the new run sets it
// from its own load, and a release that does not know it would refuse it as an
// input the workflow does not declare.
func TestContinuedRunsAreHandedNoWrittenMark(t *testing.T) {
	t.Parallel()

	input := WorkflowInput{
		ChatID:      "c",
		ExecContext: &ExecutionContext{Thread: "t"},
		Inputs:      map[string]interface{}{InputKeyWrittenInputs: writtenAll, "ticket": "42"},
	}
	assert.Equal(t, map[string]interface{}{"ticket": "42"}, lateWakeSuccessorInput(input).Inputs)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]interface{}, error) {
		return continuedInput(t, newContinueAsNewError(ctx, input, "loop", 1, &ChildWorkflowTracker{}, false)).Inputs, nil
	})
	var carried map[string]interface{}
	require.NoError(t, env.GetWorkflowResult(&carried))
	assert.Equal(t, map[string]interface{}{"ticket": "42"}, carried)
	assert.Contains(t, input.Inputs, InputKeyWrittenInputs, "the running run keeps its mark")
}
