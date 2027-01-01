// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"slices"
	"sort"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	workflow_constants "github.com/reliant-labs/reliant/internal/workflow"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"google.golang.org/protobuf/types/known/structpb"
)

// Which of a node's values were written — by the workflow's author, or sent by
// the app that started the run — as opposed to produced while it runs. In an
// end user's run only a written name gives a tool that is available by name,
// and only a written value fixes where a write goes
// (tools.endUserRule). It is decided here, from the node before its
// expressions are evaluated: afterwards a value no longer says where it came
// from.
//
// An expression is written when it reads literals, `workflow`, and inputs that
// are themselves written. Everything else (nodes, iter, trigger, …) is not.

// endUserSpawnPlaceChangeID gates the refusal of a spawn that names a worktree
// or a project in an end user's run.
const endUserSpawnPlaceChangeID = "end-user-spawn-place"

// InputKeyWrittenInputs is on the inputs of every part of an end user's run,
// and of no other run: it names the inputs that are written (writtenAll, a
// list of names) or says nothing in this part is (writtenNothing). Set by the
// runtime only (workflow.RuntimeInjectedInputs).
const InputKeyWrittenInputs = "__written_inputs"

const (
	// writtenAll: every input. The inputs of a run the app started.
	writtenAll = "*"
	// writtenNothing: this sub-workflow was chosen while the run ran, so
	// neither its inputs nor what it says itself counts.
	writtenNothing = "none"
)

// isEndUserRun reports whether inputs belong to an end user's run.
func isEndUserRun(inputs map[string]interface{}) bool {
	_, ok := inputs[InputKeyWrittenInputs]
	return ok
}

// writtenInputs reports which of inputs' fields are written. What the runtime
// puts beside the declared inputs (a loop's item, the launch event) never is.
func writtenInputs(inputs map[string]interface{}) func(field string) bool {
	listed := func(string) bool { return false }
	switch v := inputs[InputKeyWrittenInputs].(type) {
	case string:
		listed = func(string) bool { return v == writtenAll }
	case []string:
		listed = func(field string) bool { return slices.Contains(v, field) }
	case []interface{}:
		listed = func(field string) bool { return slices.Contains(v, interface{}(field)) }
	}
	return func(field string) bool {
		return field != "iter" && field != "loop" && !workflow_constants.RuntimeInjectedInputs[field] && listed(field)
	}
}

// setRootWrittenInputs marks a run's root inputs from what its root load says:
// from the app that started the run, they are written; from anything else (a
// step of another run, an automation's event), they are not. A run with no end
// user, and not started from an end user's run, has no mark.
func setRootWrittenInputs(inputs map[string]interface{}, loaded *LoadedWorkflow) {
	switch {
	case loaded.EndUserID == "" && loaded.EndUserInputs == "":
		delete(inputs, InputKeyWrittenInputs)
	case loaded.EndUserInputs == types.EndUserInputsFromApp && !IsUnattended(inputs):
		inputs[InputKeyWrittenInputs] = writtenAll
	default:
		// A load that did not say counts as another run's.
		inputs[InputKeyWrittenInputs] = []string{}
	}
}

// childInputSources is how a sub-workflow's or loop iteration's inputs were
// put together.
type childInputSources struct {
	// ref is the node's workflow reference, unevaluated.
	ref string
	// args are the node's args, unevaluated.
	args        map[string]*structpb.Value
	passthrough []string
	// fromPresets are the inputs a preset set.
	fromPresets map[string]bool
	declared    map[string]*reliantv1.Input
}

// setChildWrittenInputs marks the inputs built from parent's for a
// sub-workflow of an end user's run: a node arg or a passthrough is written
// when what it reads is, a preset's value is not, and a declared input nothing
// set keeps its default, which its author wrote.
func setChildWrittenInputs(parent, child map[string]interface{}, from childInputSources) {
	if !isEndUserRun(parent) {
		return
	}
	parentWritten := writtenInputs(parent)
	// child may already say so: a spawn's args do (buildSpawnChildInputs).
	if parent[InputKeyWrittenInputs] == writtenNothing || child[InputKeyWrittenInputs] == writtenNothing ||
		!templateWritten(from.ref, parentWritten) {
		child[InputKeyWrittenInputs] = writtenNothing
		return
	}
	written := map[string]bool{}
	for name := range from.declared {
		written[name] = !from.fromPresets[name]
	}
	for _, name := range from.passthrough {
		if _, ok := parent[name]; ok {
			written[name] = parentWritten(name)
		}
	}
	for name, value := range from.args {
		written[name] = valueWritten(value, parentWritten)
	}
	names := []string{}
	for name, ok := range written {
		if ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	child[InputKeyWrittenInputs] = names
}

// setInlineWrittenInputs marks the inputs of an inline body of an end user's
// run that receives args: what it inherits counts as it did for parent, an arg
// (args, unevaluated) when what it reads does, and a declared default does.
// The mark is the body's own (ownedKeys): parent's would count every arg.
func setInlineWrittenInputs(parent, body map[string]interface{}, args map[string]*structpb.Value, declared map[string]*reliantv1.Input, ownedKeys map[string]bool) {
	if !isEndUserRun(parent) {
		return
	}
	ownedKeys[InputKeyWrittenInputs] = true
	if parent[InputKeyWrittenInputs] == writtenNothing {
		body[InputKeyWrittenInputs] = writtenNothing
		return
	}
	parentWritten := writtenInputs(parent)
	names := []string{}
	for name := range body {
		var written bool
		arg, isArg := args[name]
		_, inherited := parent[name]
		_, isDeclared := declared[name]
		switch {
		case isArg:
			written = valueWritten(arg, parentWritten)
		case inherited:
			written = parentWritten(name)
		default:
			written = isDeclared
		}
		if written {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	body[InputKeyWrittenInputs] = names
}

// templateWritten reports whether a string, possibly a template, is written.
func templateWritten(s string, inputs func(string) bool) bool {
	if !wfcel.ContainsTemplate(s) {
		return true
	}
	exprs, err := wfcel.TemplateExpressions(s, false)
	return err == nil && wfcel.ReadsOnly(exprs, inputs)
}

// valueWritten is templateWritten for every string a value holds.
func valueWritten(v *structpb.Value, inputs func(string) bool) bool {
	switch k := v.GetKind().(type) {
	case *structpb.Value_StringValue:
		return templateWritten(k.StringValue, inputs)
	case *structpb.Value_ListValue:
		for _, item := range k.ListValue.GetValues() {
			if !valueWritten(item, inputs) {
				return false
			}
		}
	case *structpb.Value_StructValue:
		return structWritten(k.StructValue, inputs)
	}
	return true
}

func structWritten(s *structpb.Struct, inputs func(string) bool) bool {
	for _, field := range s.GetFields() {
		if !valueWritten(field, inputs) {
			return false
		}
	}
	return true
}

// writtenConfig is what node, about to run as resolved, has written: nil for a
// node that calls no tool, for a sub-workflow chosen while the run ran, and
// for every node of a spawned sub-agent, whose workflow and inputs the spawn
// chose, not the author.
func (e *StepExecutor) writtenConfig(node, resolved *reliantv1.Node) *types.WrittenConfig {
	if (e.execContext != nil && e.execContext.SpawnDepth > 0) || e.workflowInputs[InputKeyWrittenInputs] == writtenNothing {
		return nil
	}
	inputs := writtenInputs(e.workflowInputs)
	switch model.NodeType(node) {
	case model.NodeTypeCallLLM:
		return writtenAgentConfig(node.GetCallLlm(), resolved.GetCallLlm(), inputs)
	case model.NodeTypeInvokeTool:
		args := node.GetInvokeTool()
		return writtenStepConfig(args.GetTool(), args.GetParams(), inputs)
	case model.NodeTypeAction:
		args := node.GetAction()
		out := writtenStepConfig(args.GetUses(), args.GetWith(), inputs)
		if !templateWritten(model.CelStringRaw(args.GetConnection()), inputs) {
			out.Unwritten = append(out.Unwritten, "connection")
		}
		return out
	}
	return nil
}

// writtenStepConfig is a step's: whether it wrote which tool it calls, and the
// parameters whose value it did not write.
func writtenStepConfig(call *reliantv1.CelString, params map[string]*structpb.Value, inputs func(string) bool) *types.WrittenConfig {
	out := &types.WrittenConfig{Call: templateWritten(model.CelStringRaw(call), inputs)}
	for name, value := range params {
		if !valueWritten(value, inputs) {
			out.Unwritten = append(out.Unwritten, name)
		}
	}
	sort.Strings(out.Unwritten)
	return out
}

// writtenAgentConfig is an agent turn's: the tool list entries it wrote, and
// per tool the parameters it bound to a written value.
func writtenAgentConfig(raw, resolved *reliantv1.CallLLMArgs, inputs func(string) bool) *types.WrittenConfig {
	out := &types.WrittenConfig{}
	rawConfig, config := raw.GetToolsConfig(), resolved.GetToolsConfig()
	for _, list := range [][2]*reliantv1.CelStringList{
		{rawConfig.GetPreloadedTools(), config.GetPreloadedTools()},
		{rawConfig.GetLoadableTools(), config.GetLoadableTools()},
	} {
		if expr := list[0].GetExpr(); expr != "" && !templateWritten(expr, inputs) {
			continue
		}
		out.Tools = append(out.Tools, model.CelStringListValue(list[1])...)
	}

	// The connections the node names become `connection` bindings
	// (expandAgentConnections), written when all of them are.
	connectionsWritten := len(raw.GetConnections()) > 0
	for _, value := range raw.GetConnections() {
		connectionsWritten = connectionsWritten && valueWritten(value, inputs)
	}
	rawTools := rawConfig.GetTools()
	whole := rawTools[wfyaml.CELExprSentinelKey]
	for tool, params := range config.GetTools() {
		for name, value := range params.GetFields() {
			if _, null := value.GetKind().(*structpb.Value_NullValue); null {
				continue
			}
			var written bool
			switch source, own := rawTools[tool]; {
			case whole != nil:
				written = structWritten(whole, inputs)
			case own && source.GetFields()[wfyaml.CELExprSentinelKey] != nil:
				written = structWritten(source, inputs)
			case own && source.GetFields()[name] != nil:
				written = valueWritten(source.GetFields()[name], inputs)
			}
			// The node's own `connections`; a tool's own binding of another
			// connection fails the node (expandAgentConnections).
			written = written || name == "connection" && connectionsWritten
			switch {
			case !written:
				addParam(&out.Produced, tool, name)
				continue
			case types.EmptyValue(value.AsInterface()):
				addParam(&out.Empty, tool, name)
			}
			addParam(&out.Params, tool, name)
			if want, only := types.EndUserOnlyValue[tool][name]; only && types.OnlyValueIs(value.AsInterface(), want) {
				addParam(&out.OnlyValue, tool, name)
			}
		}
		for _, byTool := range []map[string][]string{out.Params, out.Empty, out.Produced, out.OnlyValue} {
			sort.Strings(byTool[tool])
		}
	}
	return out
}

// addParam records param under tool, making the map on first use.
func addParam(byTool *map[string][]string, tool, param string) {
	if *byTool == nil {
		*byTool = map[string][]string{}
	}
	(*byTool)[tool] = append((*byTool)[tool], param)
}
