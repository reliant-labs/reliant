// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// withLiveTranscript sets, on a call_llm input, which parts of the reply its
// node's save_message already declares part of the transcript
// (RuntimeContext.LiveTranscript). Any other input is returned as it is.
func withLiveTranscript[I any](input I) I {
	ai, ok := any(input).(types.ActivityInput)
	if !ok || model.NodeType(ai.Node) != model.NodeTypeCallLLM {
		return input
	}
	ai.Runtime.LiveTranscript = types.LiveTranscript{}
	// A call of the node's response tool replaces the reply's text with the
	// tool's input, so what is saved is not known to be what streams.
	if model.GetCallLLMArgs(ai.Node).GetResponseTool() == nil {
		ai.Runtime.LiveTranscript = declaredTranscript(ai.Runtime.SaveMessage, ai.Runtime.Thread)
	}
	return any(ai).(I)
}

// declaredTranscript decides, before the reply is written, what
// resolveSaveMessage will save of it whatever it turns out to be: the reply's
// text as an ordinary message of the transcript, and its tool calls. It reads
// the request the save itself is resolved from, so the two cannot disagree
// about an input. Everything it cannot settle now (an expression that reads the
// output, one that does not parse or evaluate) is not declared.
func declaredTranscript(req *types.SaveMessageRequest, thread string) types.LiveTranscript {
	var none types.LiveTranscript
	if req == nil || req.Config == nil {
		return none
	}
	config := req.Config
	if t, ok := req.Inputs["thread"].(string); ok && t != "" {
		thread = t
	}
	if thread == "" {
		return none
	}

	role := model.CelStringRaw(config.GetRole())
	if role != "assistant" && !isTemplateOf(role, "output.message.role") {
		return none
	}
	if !isTemplateOf(model.CelStringRaw(config.GetContent()), "output.message.text") {
		return none
	}
	// A reply has neither; a config that sets one saves something else too.
	if model.CelStringRaw(config.GetToolResults()) != "" || model.CelStringRaw(config.GetAttachments()) != "" {
		return none
	}

	workflowCtx := req.Workflow
	scope := saveMessageScope{Inputs: req.Inputs, Workflow: &workflowCtx, Iter: req.Iter}
	if !conditionHolds(config, scope) || !styleShows(config, scope) {
		return none
	}
	return types.LiveTranscript{
		Text:      true,
		ToolCalls: isTemplateOf(model.CelStringRaw(config.GetToolCalls()), "output.tool_calls"),
	}
}

// conditionHolds reports whether config's condition is settled and true.
func conditionHolds(config *reliantv1.SaveMessageConfig, scope saveMessageScope) bool {
	cond := model.DirectCelExpr(config.GetCondition())
	if cond == "" {
		return true
	}
	if !settledAtDispatch(cond, true) {
		return false
	}
	holds, err := wfcel.EvaluateBool(cond, scope.celContext(nil))
	return err == nil && holds
}

// styleShows reports whether config's display style is settled and one the
// transcript shows. A style this build does not know does not count.
func styleShows(config *reliantv1.SaveMessageConfig, scope saveMessageScope) bool {
	raw := model.CelStringRaw(config.GetDisplayStyle())
	if raw == "" {
		return true
	}
	if !settledAtDispatch(raw, false) {
		return false
	}
	style, err := wfcel.EvaluateTemplate(raw, scope.celContext(nil))
	if err != nil {
		return false
	}
	switch style {
	case "", "info", "warning", "success":
		return true
	}
	return false
}

// settledAtDispatch reports whether every expression in s has, at dispatch, the
// value it will have at the save.
func settledAtDispatch(s string, rawCEL bool) bool {
	exprs, err := wfcel.TemplateExpressions(s, rawCEL)
	if err != nil {
		return false
	}
	settled, err := wfcel.SettledAtDispatch(exprs)
	return err == nil && settled
}

// isTemplateOf reports whether s is {{ expr }} and nothing else.
func isTemplateOf(s, expr string) bool {
	inner, ok := strings.CutPrefix(strings.TrimSpace(s), "{{")
	if !ok {
		return false
	}
	inner, ok = strings.CutSuffix(inner, "}}")
	return ok && strings.TrimSpace(inner) == expr
}
