// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func TestDeclaredTranscript(t *testing.T) {
	t.Parallel()
	var (
		none = types.LiveTranscript{}
		text = types.LiveTranscript{Text: true}
		all  = types.LiveTranscript{Text: true, ToolCalls: true}
	)
	cond := func(expr string) func(*reliantv1.SaveMessageConfig) {
		return func(c *reliantv1.SaveMessageConfig) { c.Condition = &reliantv1.DirectCelBool{Expr: expr} }
	}
	style := func(s string) func(*reliantv1.SaveMessageConfig) {
		return func(c *reliantv1.SaveMessageConfig) { c.DisplayStyle = celExpr(s) }
	}
	content := func(s string) func(*reliantv1.SaveMessageConfig) {
		return func(c *reliantv1.SaveMessageConfig) { c.Content = celExpr(s) }
	}
	cases := []struct {
		name string
		edit func(*reliantv1.SaveMessageConfig)
		want types.LiveTranscript
	}{
		{"the agent's own save", nil, all},
		{"spacing inside the braces", content("{{ output.message.text }}"), all},
		{"literal assistant role", func(c *reliantv1.SaveMessageConfig) { c.Role = celExpr("assistant") }, all},
		{"no tool calls saved", func(c *reliantv1.SaveMessageConfig) { c.ToolCalls = nil }, text},
		{"tool calls filtered", func(c *reliantv1.SaveMessageConfig) {
			c.ToolCalls = celExpr("{{output.tool_calls.filter(t, t.name != 'x')}}")
		}, text},

		{"another role", func(c *reliantv1.SaveMessageConfig) { c.Role = celExpr("system") }, none},
		{"no role", func(c *reliantv1.SaveMessageConfig) { c.Role = nil }, none},
		{"no content", content(""), none},
		{"text around the reply", content("Result: {{output.message.text}}"), none},
		{"text decided by the reply", content("{{size(output.tool_calls) > 0 ? '' : output.message.text}}"), none},
		{"tool results saved", func(c *reliantv1.SaveMessageConfig) { c.ToolResults = celExpr("{{output.tool_results}}") }, none},
		{"attachments saved", func(c *reliantv1.SaveMessageConfig) { c.Attachments = celExpr("{{inputs.files}}") }, none},

		{"condition true", cond("inputs.show"), all},
		{"condition false", cond("!inputs.show"), none},
		{"condition reads the output", cond("inputs.show || output.done"), none},
		{"condition reads another node", cond("nodes.check.status == 'ok'"), none},
		{"condition reads the clock", cond("now() > '2000'"), none},
		{"condition reads a missing input", cond("inputs.absent"), none},
		{"condition is not a bool", cond("inputs.style"), none},
		{"condition does not parse", cond("inputs.show &&"), none},

		{"style info", style("info"), all},
		{"style from an input", style("{{inputs.style}}"), all},
		{"style hidden", style("hidden"), none},
		{"style hidden from an input", style("{{inputs.hidden_style}}"), none},
		{"style unknown", style("loud"), none},
		{"style reads the output", style("{{output.done ? 'hidden' : 'info'}}"), none},
		{"style reads another node", style("{{nodes.check.style}}"), none},
		{"style does not close", style("{{inputs.style"), none},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := agentAssistantSave()
			if tc.edit != nil {
				tc.edit(config)
			}
			req := saveRequest(config, map[string]interface{}{"show": true, "style": "info", "hidden_style": "hidden"})
			require.Equal(t, tc.want, declaredTranscript(req, "thread-1"))
		})
	}

	require.Equal(t, none, declaredTranscript(nil, "thread-1"), "no save_message")
	require.Equal(t, none, declaredTranscript(&types.SaveMessageRequest{}, "thread-1"), "no config")
	require.Equal(t, none, declaredTranscript(&types.SaveMessageRequest{Config: agentAssistantSave()}, ""), "no thread")
}

// Which builtin workflows declare their reply before it is written.
func TestDeclaredTranscript_Builtins(t *testing.T) {
	t.Parallel()
	got := map[string]types.LiveTranscript{}
	files, err := fs.Glob(builtin.BuiltinWorkflowsFS, "*.yaml")
	require.NoError(t, err)
	for _, file := range files {
		data, err := builtin.BuiltinWorkflowsFS.ReadFile(file)
		require.NoError(t, err)
		wf, err := wfyaml.ParseWorkflow(data)
		require.NoError(t, err, file)
		closuredigest.WalkNodes(wf, func(_ string, node *reliantv1.Node) {
			if model.NodeType(node) != model.NodeTypeCallLLM {
				return
			}
			in := callLLMInput(nil)
			in.Node = node
			if node.GetSaveMessage() != nil {
				in.Runtime.SaveMessage = saveRequest(node.GetSaveMessage(), nil)
			}
			got[strings.TrimSuffix(file, ".yaml")+"/"+node.GetId()] = withLiveTranscript(in).Runtime.LiveTranscript
		})
	}
	all := types.LiveTranscript{Text: true, ToolCalls: true}
	require.Equal(t, map[string]types.LiveTranscript{
		"agent/call_llm":                  all,
		"conversation/call_llm":           all,
		"autopilot-agent/call_llm":        {},
		"review-agent/call_llm":           {},
		"structured-agent/call_llm":       {},
		"daily-brief/decide":              {},
		"daily-brief/write":               {},
		"daily-brief/extract":             {},
		"parallel-compete/improve_prompt": {},
	}, got)
}

// The wrapper hands the activity the declaration, and no payload carries it.
func TestWrapper_SetsLiveTranscript(t *testing.T) {
	t.Parallel()
	const name = "CallLLM"
	var seen types.LiveTranscript
	h := newWrapperHarness(t, name, func(_ context.Context, in types.ActivityInput) (*reliantv1.CallLLMOutput, error) {
		seen = in.Runtime.LiveTranscript
		return thinkingCallLLMOutput(), nil
	})
	_, err := h.run(t, name, callLLMInput(saveRequest(agentAssistantSave(), nil)))
	require.NoError(t, err)
	require.Equal(t, types.LiveTranscript{Text: true, ToolCalls: true}, seen)

	in := callLLMInput(nil)
	before, err := json.Marshal(in)
	require.NoError(t, err)
	in.Runtime.LiveTranscript = types.LiveTranscript{Text: true, ToolCalls: true}
	after, err := json.Marshal(in)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after))

	in.Node = &reliantv1.Node{Id: "run", Type: model.NodeTypeRun}
	in.Runtime.LiveTranscript = types.LiveTranscript{}
	in.Runtime.SaveMessage = saveRequest(agentAssistantSave(), nil)
	require.Zero(t, withLiveTranscript(in).Runtime.LiveTranscript, "only a call_llm reply streams")
}

// A node with a response tool declares nothing: a call of that tool replaces
// the reply's text with the tool's input, so the text that streams is not
// known to be the text that is saved.
func TestWithLiveTranscript_ResponseTool(t *testing.T) {
	t.Parallel()
	in := callLLMInput(saveRequest(agentAssistantSave(), nil))
	in.Node.Args = &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{}}
	require.Equal(t, types.LiveTranscript{Text: true, ToolCalls: true}, withLiveTranscript(in).Runtime.LiveTranscript)

	in.Node.Args = &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{ResponseTool: &reliantv1.ResponseTool{Name: celExpr("report")}}}
	require.Zero(t, withLiveTranscript(in).Runtime.LiveTranscript)
}
