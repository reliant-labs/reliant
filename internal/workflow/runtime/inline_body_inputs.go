// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"maps"
	"reflect"
	"slices"

	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// inlineBodyArgsChangeID gates handing an inline body its node's args.
// Histories recorded before it ran the body on the parent's inputs alone, and
// a branch on `has(inputs.<arg>)` must replay the way it ran. Asked only for a
// body whose node sets args, so no other run records it.
const inlineBodyArgsChangeID = "inline-body-receives-args"

func inlineBodyReceivesArgs(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, inlineBodyArgsChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// InlineBodyArgs is the args an inline body receives: each one that names no
// input of the enclosing workflow, and each one the body declares in its own
// `inputs:`. An arg that would replace an inherited input the body does not
// declare is left out, as every arg was before bodies received any. The YAML
// parser reads an unknown key on the node as an arg, and workflows carry such
// keys: get-it-right's loop, and every copy of it, sets `ask: "inputs.ask"`,
// which as an arg would turn the run's own ask into that text.
func InlineBodyArgs[V any](parent map[string]interface{}, args map[string]V, declared map[string]*reliantv1.Input) map[string]V {
	received := make(map[string]V, len(args))
	for key, value := range args {
		// The iteration's context, and which inputs are written, are the
		// engine's to set.
		if key == "loop" || key == "iter" || key == InputKeyWrittenInputs {
			continue
		}
		_, inherited := parent[key]
		if _, declares := declared[key]; inherited && !declares {
			continue
		}
		received[key] = value
	}
	return received
}

// InlineBodyInputs is the input map of an inline body whose node sets args:
// the enclosing workflow's inputs, which every inline body sees, under the
// args it receives (InlineBodyArgs), already evaluated. The second result
// names the keys that are the body's own, which a later update of the
// enclosing inputs must not replace.
//
// declared is the body's `inputs:`. It types the args and supplies the
// defaults of inputs that neither the args nor the enclosing workflow set, as
// for a ref'd workflow. It never touches an inherited value.
//
// The approval of an activation resolves a body's privileges with it too, so
// what is approved is what runs.
func InlineBodyInputs(parent, args map[string]interface{}, declared map[string]*reliantv1.Input) (map[string]interface{}, map[string]bool) {
	own := InlineBodyArgs(parent, args, declared)
	schema := make(map[string]*reliantv1.Input, len(declared))
	for name, input := range declared {
		_, passed := own[name]
		if _, inherited := parent[name]; passed || !inherited {
			schema[name] = input
		}
	}
	if len(schema) > 0 {
		own = ApplyDefaultsForRuntime(own, schema)
	}

	inputs := make(map[string]interface{}, len(parent)+len(own))
	maps.Copy(inputs, parent)
	ownedKeys := make(map[string]bool, len(own))
	if _, setsModel := own["model"]; setsModel {
		// The parent's preset did not choose this model.
		delete(inputs, inputKeyPresetModel)
		ownedKeys[inputKeyPresetModel] = true
	}
	overlayNodeArgs(inputs, ownedKeys, own)

	// Last, as for a ref'd child: no arg may undo what the run is.
	propagateUnattended(parent, inputs)
	propagateActingIdentity(parent, inputs)
	propagateTrigger(parent, inputs)
	propagateFailure(parent, inputs)
	propagateProviderPreference(parent, inputs)
	propagateMemoryPolicy(parent, inputs, nil)
	return inputs, ownedKeys
}

// inheritedInputs keeps an inline body that has its own map (its node sets
// args) on its parent's live inputs. A body without args shares the parent's
// map and needs none of this.
type inheritedInputs struct {
	parent, body map[string]interface{}
	ownedKeys    map[string]bool
	seen         map[string]interface{} // the parent's inputs as last copied
}

// followParentInputs keeps body on what changes in parent while the body runs
// (a model or mode the user switches), until the returned func is called.
//
// The body's map is registered for its thread too, but a thread has one
// registered map: a body nested in this one on the same thread takes its
// place, and leaves none behind.
func (t *ChildWorkflowTracker) followParentInputs(parent, body map[string]interface{}, ownedKeys map[string]bool) func() {
	if t == nil {
		return func() {}
	}
	inherited := &inheritedInputs{parent: parent, body: body, ownedKeys: ownedKeys, seen: maps.Clone(parent)}
	t.inheritedInputs = append(t.inheritedInputs, inherited)
	return func() {
		t.inheritedInputs = slices.DeleteFunc(t.inheritedInputs, func(i *inheritedInputs) bool { return i == inherited })
	}
}

// syncInheritedInputs passes a change of any input map on to the inline bodies
// under it. In the order they started, so an outer body has it before the
// bodies nested in it.
func (t *ChildWorkflowTracker) syncInheritedInputs() {
	for _, inherited := range t.inheritedInputs {
		inherited.sync()
	}
}

// sync copies what changed on the parent since the last sync, except the
// body's own keys. Only changes are copied, so an update sent to the body's
// thread alone stands.
func (i *inheritedInputs) sync() {
	for key, value := range i.parent {
		if previous, ok := i.seen[key]; (ok && reflect.DeepEqual(previous, value)) || i.ownedKeys[key] {
			continue
		}
		i.body[key] = value
	}
	for key := range i.seen {
		if _, ok := i.parent[key]; !ok && !i.ownedKeys[key] {
			delete(i.body, key)
		}
	}
	i.seen = maps.Clone(i.parent)
}

// argInputs names the keys of a live input map whose values come from the args
// of an inline body around it. Whatever runs on the map, or on one made from
// it, keeps them when the run's own inputs change.
type argInputs struct {
	inputs map[string]interface{}
	keys   map[string]bool
}

// holdArgKeys records keys for inputs until the returned func is called.
func (t *ChildWorkflowTracker) holdArgKeys(inputs map[string]interface{}, keys map[string]bool) func() {
	if t == nil || len(keys) == 0 {
		return func() {}
	}
	held := &argInputs{inputs: inputs, keys: keys}
	t.argInputs = append(t.argInputs, held)
	return func() {
		t.argInputs = slices.DeleteFunc(t.argInputs, func(a *argInputs) bool { return a == held })
	}
}

// argKeys is what holdArgKeys recorded for this very map, nil for any other:
// nothing changes for a run without inline args.
func (t *ChildWorkflowTracker) argKeys(inputs map[string]interface{}) map[string]bool {
	if t == nil || inputs == nil {
		return nil
	}
	at := reflect.ValueOf(inputs).Pointer()
	for _, held := range t.argInputs {
		if reflect.ValueOf(held.inputs).Pointer() == at {
			return held.keys
		}
	}
	return nil
}

// withArgKeys is owned and inherited together. Neither is changed.
func withArgKeys(owned, inherited map[string]bool) map[string]bool {
	if len(inherited) == 0 {
		return owned
	}
	all := make(map[string]bool, len(owned)+len(inherited))
	maps.Copy(all, inherited)
	maps.Copy(all, owned)
	return all
}

// passedArgKeys are the keys a ref'd child's inputs take by passthrough from
// values an inline body's args set, and that its node's own args do not set.
func (t *ChildWorkflowTracker) passedArgKeys(parent map[string]interface{}, node *reliantv1.Node) map[string]bool {
	held := t.argKeys(parent)
	if len(held) == 0 {
		return nil
	}
	args := model.NodeMergedSubWorkflowInputs(node)
	passed := map[string]bool{}
	for _, name := range model.NodePassthrough(node) {
		if _, set := args[name]; held[name] && !set {
			passed[name] = true
		}
	}
	return passed
}

// iterationArgKeys are the keys of one iteration's inputs that args set: the
// loop's own (own), and those of the bodies around it.
func (e *InlineLoopExecutor) iterationArgKeys(own map[string]bool) map[string]bool {
	if e.inputPolicy() == core.InputPolicyInlineInheritParentInputs {
		return withArgKeys(own, e.childTracker.argKeys(e.workflowInputs))
	}
	return e.childTracker.passedArgKeys(e.workflowInputs, e.loopStep.Node)
}

// inlineLoopBodyInputs is one iteration's inputs for an inline loop body, and
// the keys that are the body's own. The loop's args are evaluated per
// iteration, in the scope the loop sits in plus its own iter, as for a ref'd
// body.
func (e *InlineLoopExecutor) inlineLoopBodyInputs(ctx workflow.Context, iterCtx, prevOutputs map[string]interface{}) (map[string]interface{}, map[string]bool, error) {
	args := InlineBodyArgs(e.workflowInputs, model.GetLoopArgs(e.loopStep.Node).GetArgs(), e.subWorkflow.GetInputs())
	if len(args) == 0 || !inlineBodyReceivesArgs(ctx) {
		inputs := make(map[string]interface{}, len(e.workflowInputs)+2)
		maps.Copy(inputs, e.workflowInputs)
		return inputs, nil, nil
	}
	evalResult, err := EvaluateNodeConfig(
		&reliantv1.Node{
			Id:   e.loopID,
			Type: model.NodeTypeLoop,
			Args: &reliantv1.Node_Loop{Loop: &reliantv1.LoopArgs{Args: args}},
		},
		e.nodeOutputs,
		e.workflowID,
		e.workflowIdentity(),
		e.workflowInputs,
		iterCtx,
		loopBodyOutputs(prevOutputs),
		e.execContext,
	)
	if err != nil {
		return nil, nil, err
	}
	declared := e.subWorkflow.GetInputs()
	inputs, ownedKeys := InlineBodyInputs(e.workflowInputs, model.NodeMergedSubWorkflowInputs(evalResult), declared)
	setInlineWrittenInputs(e.workflowInputs, inputs, args, declared, ownedKeys)
	return inputs, ownedKeys, nil
}
