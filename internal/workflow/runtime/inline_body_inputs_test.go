// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/core"
)

// A workflow or loop node's args reach its inline body as inputs.<name>, as
// they reach a ref'd workflow (#4748): typed and defaulted by the inputs the
// body declares, and over an enclosing input of the same name when the body
// declares it, inside the body only. The daily brief had to pass its prompt some other way.
const inlineBodyArgsYAML = `
name: agent
entry: [plan]
daemon:
  id: daemon-1
inputs:
  topic: {type: string, default: outer}
  kept: {type: string, default: from-parent}
nodes:
  - id: plan
    type: compute
    outputs: {found: "{{ 'three bugs' }}"}
  - id: body
    type: workflow
    args:
      findings: "{{ nodes.plan.found }}"
      topic: inner
      count: "{{ 2 }}"
    inline:
      inputs:
        count: {type: integer}
        topic: {type: string}
        tone: {type: string, default: plain}
        kept: {type: string, default: never-used}
      entry: [nested]
      nodes:
        - id: nested
          type: workflow
          args: {deep: "{{ inputs.findings + '!' }}"}
          inline:
            entry: [c]
            nodes:
              - id: c
                type: compute
                outputs: {seen: "{{ [inputs.deep, inputs.findings, inputs.topic, inputs.tone, inputs.kept] }}"}
            outputs: {seen: "{{ nodes.c.seen }}"}
      outputs:
        seen: "{{ nodes.nested.seen }}"
        next: "{{ inputs.count + 1 }}"
  - id: seq
    type: loop
    while: iter.iteration < 2
    args: {label: "{{ nodes.plan.found + ' ' + string(iter.iteration) }}"}
    inline:
      entry: [c]
      nodes:
        - id: c
          type: compute
          outputs: {label: "{{ inputs.label + ' ' + inputs.topic }}"}
      outputs: {label: "{{ nodes.c.label }}"}
  - id: par
    type: loop
    parallel: true
    items: "{{ ['a', 'b'] }}"
    key: "{{ iter.item }}"
    args: {label: "{{ iter.item + ' ' + nodes.plan.found }}"}
    inline:
      entry: [c]
      nodes:
        - id: c
          type: compute
          outputs: {label: "{{ inputs.label }}"}
      outputs: {label: "{{ nodes.c.label }}"}
  - id: after
    type: compute
    outputs:
      topic: "{{ inputs.topic }}"
      leaked: "{{ has(inputs.findings) || has(inputs.label) }}"
edges:
  - {from: plan, default: body}
  - {from: body, default: seq}
  - {from: seq, default: par}
  - {from: par, default: after}
outputs:
  seen: "{{ nodes.body.seen }}"
  next: "{{ nodes.body.next }}"
  seq: "{{ nodes.seq.label }}"
  par_a: "{{ nodes.par._results.a.label }}"
  par_b: "{{ nodes.par._results.b.label }}"
  topic: "{{ nodes.after.topic }}"
  leaked: "{{ nodes.after.leaked }}"
`

func (s *MachineBlipRunSuite) runInlineBody(yaml string, legacy bool, gate func(e *subAgentFailureEnv)) WorkflowResult {
	var e *subAgentFailureEnv
	e, _, input := s.setupYAML("chat-inline-args", yaml, true,
		func(context.Context, map[string]interface{}, int) (map[string]interface{}, error) {
			if gate != nil {
				gate(e)
			}
			return gatePassed(), nil
		})
	if legacy {
		e.env.OnGetVersion(inlineBodyArgsChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	e.env.ExecuteWorkflow(DynamicWorkflow, input)
	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	var result WorkflowResult
	s.Require().NoError(e.env.GetWorkflowResult(&result))
	return result
}

func (s *MachineBlipRunSuite) TestInlineBodiesReceiveTheirNodesArgs() {
	result := s.runInlineBody(inlineBodyArgsYAML, false, nil)

	s.Equal([]interface{}{"three bugs!", "three bugs", "inner", "plain", "from-parent"}, result.Outputs["seen"])
	s.EqualValues(3, result.Outputs["next"], "a declared integer input is an integer in the body")
	s.Equal("three bugs 1 outer", result.Outputs["seq"], "a loop's args are evaluated for each iteration")
	s.Equal("a three bugs", result.Outputs["par_a"])
	s.Equal("b three bugs", result.Outputs["par_b"])
	s.Equal("outer", result.Outputs["topic"], "an arg replaces an input inside the body only")
	s.Equal(false, result.Outputs["leaked"])
}

// A run recorded before bodies received args replays with them ignored: its
// recorded commands followed the branch it took without them.
func (s *MachineBlipRunSuite) TestARunRecordedBeforeInlineBodyArgsStillIgnoresThem() {
	result := s.runInlineBody(`
name: agent
entry: [body, each]
daemon:
  id: daemon-1
inputs:
  topic: {type: string, default: outer}
nodes:
  - id: body
    type: workflow
    args: {topic: inner, extra: x}
    inline:
      inputs: {topic: {type: string}}
      entry: [c]
      nodes:
        - {id: c, type: compute, outputs: {got: "{{ has(inputs.extra) ? 'args' : inputs.topic }}"}}
      outputs: {got: "{{ nodes.c.got }}"}
  - id: each
    type: loop
    while: iter.iteration < 1
    args: {topic: inner, extra: x}
    inline:
      inputs: {topic: {type: string}}
      entry: [c]
      nodes:
        - {id: c, type: compute, outputs: {got: "{{ has(inputs.extra) ? 'args' : inputs.topic }}"}}
      outputs: {got: "{{ nodes.c.got }}"}
outputs:
  body: "{{ nodes.body.got }}"
  each: "{{ nodes.each.got }}"
`, true, nil)
	s.Equal("outer", result.Outputs["body"])
	s.Equal("outer", result.Outputs["each"])
}

// A key on the node that is no field of it is parsed as an arg, and one that
// names an input of the workflow never replaces it unless the body declares
// it: get-it-right's loop and every copy of it carry `ask: "inputs.ask"`,
// ignored since they were written.
func (s *MachineBlipRunSuite) TestAnUndeclaredArgNeverReplacesAnInheritedInput() {
	result := s.runInlineBody(`
name: agent
entry: [body]
daemon:
  id: daemon-1
inputs:
  ask: {type: boolean, default: true}
nodes:
  - id: body
    type: workflow
    ask: "inputs.ask"
    inline:
      entry: [each]
      nodes:
        - id: each
          type: loop
          while: iter.iteration < 1
          ask: "inputs.ask"
          args: {extra: x}
          inline:
            entry: [c]
            nodes:
              - {id: c, type: compute, outputs: {got: "{{ inputs.ask && inputs.extra == 'x' }}"}}
            outputs: {got: "{{ nodes.c.got }}"}
      outputs: {got: "{{ nodes.each.got }}"}
outputs:
  got: "{{ nodes.body.got }}"
`, false, nil)
	s.Equal(true, result.Outputs["got"])
}

// A body with args has a map of its own, and still follows what the user
// changes on the run while it runs, except the inputs its args set. The step
// that is running when the change lands sits in a loop nested in the body, so
// nothing of the body's own steps passes the change on.
func (s *MachineBlipRunSuite) TestAnInlineBodyWithArgsFollowsLaterInputUpdates() {
	result := s.runInlineBody(`
name: agent
entry: [body]
daemon:
  id: daemon-1
inputs:
  tone: {type: string, default: before}
  topic: {type: string, default: before}
nodes:
  - id: body
    type: workflow
    args: {topic: mine}
    inline:
      inputs: {topic: {type: string}}
      entry: [each]
      nodes:
        - id: each
          type: loop
          while: iter.iteration < 2
          inline:
            entry: [gate]
            nodes:
              - {id: gate, type: run, command: "true"}
              - {id: c, type: compute, outputs: {got: "{{ inputs.tone + ' ' + inputs.topic }}"}}
            edges:
              - {from: gate, default: c}
            outputs: {got: "{{ nodes.c.got }}"}
      outputs: {got: "{{ nodes.each.got }}"}
outputs:
  got: "{{ nodes.body.got }}"
`, false, func(e *subAgentFailureEnv) {
		e.env.SignalWorkflow("update_workflow_state", map[string]interface{}{"tone": "after", "topic": "after"})
	})
	s.Equal("after mine", result.Outputs["got"])
}

// What an inline body's args set stays set in everything nested in it when the
// user changes that input on the run: a body with args of its own, one with
// none, a loop's iteration, and a body inside that. Each shares the thread, so
// the innermost is the one the update is written to. What no args set follows
// the run.
func (s *MachineBlipRunSuite) TestNestedBodiesKeepTheOuterBodysArgsOnALaterInputUpdate() {
	const innermost = `
entry: [gate]
nodes:
  - {id: gate, type: run, command: "true"}
  - {id: c, type: compute, outputs: {got: "{{ inputs.tone + ' ' + inputs.topic }}"}}
edges:
  - {from: gate, default: c}
outputs: {got: "{{ nodes.c.got }}"}`
	nest := func(header, body string) string {
		indent := func(text, by string) string {
			return strings.ReplaceAll(strings.TrimPrefix(text, "\n"), "\n", "\n"+by)
		}
		return `
entry: [n]
nodes:
  - id: n
    ` + indent(header, "    ") + `
    inline:
      ` + indent(body, "      ") + `
outputs: {got: "{{ nodes.n.got }}"}`
	}
	const (
		plain    = "type: workflow"
		withArgs = "type: workflow\nargs: {extra: x}"
		loop     = "type: loop\nwhile: iter.iteration < 1"
	)
	for name, body := range map[string]string{
		"a body with args":               nest(withArgs, innermost),
		"a body without args":            nest(plain, innermost),
		"a body without args in another": nest(withArgs, nest(plain, innermost)),
		"a body in a loop":               nest(loop, nest(plain, innermost)),
		"a body with args in a loop":     nest(loop+"\nargs: {extra: x}", nest(withArgs, innermost)),
	} {
		s.Run(name, func() {
			outer := nest("type: workflow\nargs: {topic: mine}", "\ninputs: {topic: {type: string}}"+body)
			result := s.runInlineBody(`
name: agent
daemon:
  id: daemon-1
inputs:
  tone: {type: string, default: before}
  topic: {type: string, default: before}`+outer[:strings.Index(outer, "\noutputs:")]+`
outputs: {got: "{{ nodes.n.got }}"}
`, false, func(e *subAgentFailureEnv) {
				e.env.SignalWorkflow("update_workflow_state", map[string]interface{}{"tone": "after", "topic": "after"})
			})
			s.Equal("after mine", result.Outputs["got"])
		})
	}
}

// In an end user's run an inline body's arg counts as written only when what it
// reads does. The body inherits the rest, and no later sync of its inputs puts
// the enclosing workflow's mark, under which every arg counts, in its place.
func TestInlineBodyArgs_InAnEndUsersRunCountAsWrittenWhenTheirSourceDoes(t *testing.T) {
	t.Parallel()
	args := map[string]*structpb.Value{
		"fixed":               structpb.NewStringValue("acme/web"),
		"copied":              structpb.NewStringValue("{{ inputs.repo }}"),
		"found":               structpb.NewStringValue("{{ nodes.plan.repo }}"),
		"item":                structpb.NewStringValue("{{ iter.iteration }}"),
		"repo":                structpb.NewStringValue("{{ nodes.plan.repo }}"),
		InputKeyWrittenInputs: structpb.NewStringValue(writtenAll),
	}
	declared := map[string]*reliantv1.Input{
		"repo": {Type: "string"},
		"tone": {Type: "string", Config: &reliantv1.Input_StringInput{StringInput: &reliantv1.StringInputConfig{Default: stringPointer("plain")}}},
	}
	parent := map[string]interface{}{InputKeyWrittenInputs: writtenAll, "repo": "a/b", "kept": "k", "chat_id": "c"}
	raw := InlineBodyArgs(parent, args, declared)
	evaluated := make(map[string]interface{}, len(raw))
	for name := range raw {
		evaluated[name] = "v"
	}
	body, owned := InlineBodyInputs(parent, evaluated, declared)
	setInlineWrittenInputs(parent, body, raw, declared, owned)
	assert.Equal(t, []string{"copied", "fixed", "kept", "tone"}, body[InputKeyWrittenInputs])

	loop := &InlineLoopExecutor{
		workflowInputs:     parent,
		invocationContract: &core.SubWorkflowContract{InputPolicy: core.InputPolicyInlineInheritParentInputs},
		iterationOwnedKeys: owned,
	}
	loop.syncIterationInputs(body)
	assert.False(t, writtenInputs(body)("found"))
	assert.False(t, writtenInputs(body)("repo"))

	// A body nested in that one judges its args by what this one says.
	nestedArgs := map[string]*structpb.Value{"deep": structpb.NewStringValue("{{ inputs.found }}"), "ok": structpb.NewStringValue("{{ inputs.fixed }}")}
	nested, nestedOwned := InlineBodyInputs(body, map[string]interface{}{"deep": "v", "ok": "v"}, nil)
	setInlineWrittenInputs(body, nested, nestedArgs, nil, nestedOwned)
	assert.False(t, writtenInputs(nested)("deep"))
	assert.False(t, writtenInputs(nested)("found"))
	assert.True(t, writtenInputs(nested)("ok"))

	parent[InputKeyWrittenInputs] = writtenNothing
	setInlineWrittenInputs(parent, body, raw, declared, owned)
	assert.Equal(t, writtenNothing, body[InputKeyWrittenInputs])

	// Any other run has no mark, and an arg cannot give it one.
	plain := map[string]interface{}{"repo": "a/b"}
	body, owned = InlineBodyInputs(plain, map[string]interface{}{InputKeyWrittenInputs: writtenAll, "fixed": "v"}, nil)
	setInlineWrittenInputs(plain, body, args, nil, owned)
	assert.False(t, isEndUserRun(body))
}

// A ref'd loop body keeps its own mark when its inputs are synced from the
// enclosing workflow's before each step.
func TestSyncRefdIterationInputs_KeepsWhichInputsAreWritten(t *testing.T) {
	t.Parallel()
	parent := map[string]interface{}{InputKeyWrittenInputs: writtenAll, "mode": "new", "other": "x"}
	iter := map[string]interface{}{InputKeyWrittenInputs: []string{"mode"}, "mode": "old", "found": "a/b"}
	syncRefdIterationInputs(parent, iter)
	assert.Equal(t, map[string]interface{}{InputKeyWrittenInputs: []string{"mode"}, "mode": "new", "found": "a/b"}, iter)
	assert.False(t, writtenInputs(iter)("found"))
}

func TestPassedArgKeys_FollowAnArgIntoARefdChild(t *testing.T) {
	t.Parallel()
	tracker := &ChildWorkflowTracker{}
	parent := map[string]interface{}{"topic": "mine", "tone": "mine", "mode": "a"}
	release := tracker.holdArgKeys(parent, map[string]bool{"topic": true, "tone": true})
	node := &reliantv1.Node{Type: "workflow", Args: &reliantv1.Node_Workflow{Workflow: &reliantv1.SubWorkflowArgs{
		Passthrough: []string{"topic", "tone", "mode"},
		Args:        map[string]*structpb.Value{"tone": structpb.NewStringValue("own")},
	}}}
	assert.Equal(t, map[string]bool{"topic": true}, tracker.passedArgKeys(parent, node))
	assert.Nil(t, tracker.passedArgKeys(maps.Clone(parent), node), "another map with the same values is not this one")
	release()
	assert.Nil(t, tracker.argKeys(parent))
}

func TestInlineBodyInputs_ArgsCannotChangeWhatTheRunIs(t *testing.T) {
	t.Parallel()
	parent := map[string]interface{}{
		InputKeyUnattended:  true,
		inputKeyPresetModel: map[string]interface{}{"tags": []interface{}{"fast"}},
		"model":             map[string]interface{}{"tags": []interface{}{"fast"}},
		"iter":              map[string]interface{}{"iteration": 3},
	}
	inputs, owned := InlineBodyInputs(parent, map[string]interface{}{
		InputKeyUnattended:     false,
		InputKeyActingIdentity: "app",
		"model":                map[string]interface{}{"id": "m"},
		"iter":                 "mine",
	}, map[string]*reliantv1.Input{InputKeyUnattended: {Type: "boolean"}, "model": {Type: "model"}, "iter": {Type: "string"}})

	assert.Equal(t, true, inputs[InputKeyUnattended], "an unattended run stays unattended")
	assert.NotContains(t, inputs, InputKeyActingIdentity)
	assert.Equal(t, parent["iter"], inputs["iter"], "the iteration's context is the engine's")
	assert.Equal(t, map[string]interface{}{"id": "m"}, inputs["model"])
	assert.NotContains(t, inputs, inputKeyPresetModel, "the parent's preset did not pick the body's model")
	assert.True(t, owned["model"])
	assert.False(t, owned["iter"])
	assert.Equal(t, map[string]interface{}{"tags": []interface{}{"fast"}}, parent["model"], "the parent's map is not written")
}

func TestSyncInheritedInputs_CopiesOnlyWhatChangedThroughNestedBodies(t *testing.T) {
	t.Parallel()
	tracker := &ChildWorkflowTracker{}
	root := map[string]interface{}{"mode": "a", "model": "a", "gone": "a"}
	outer := map[string]interface{}{"mode": "a", "model": "own", "gone": "a"}
	inner := map[string]interface{}{"mode": "a", "model": "own", "gone": "a"}
	stopOuter := tracker.followParentInputs(root, outer, map[string]bool{"model": true})
	stopInner := tracker.followParentInputs(outer, inner, map[string]bool{})

	inner["mode"] = "thread" // the user set it on the inner body's thread alone
	root["model"] = "b"
	delete(root, "gone")
	tracker.syncInheritedInputs()
	assert.Equal(t, map[string]interface{}{"mode": "a", "model": "own"}, outer)
	assert.Equal(t, map[string]interface{}{"mode": "thread", "model": "own"}, inner)

	root["mode"] = "b"
	tracker.syncInheritedInputs()
	assert.Equal(t, "b", inner["mode"], "a later change of the run reaches both")

	stopInner()
	stopOuter()
	assert.Empty(t, tracker.inheritedInputs)
}

// The keys a loop's args set are the body's: a step re-dispatched after a
// pause picks up the run's new inputs and keeps them.
func TestSyncIterationInputs_KeepsWhatTheLoopsArgsSet(t *testing.T) {
	t.Parallel()
	e := &InlineLoopExecutor{
		workflowInputs:     map[string]interface{}{"mode": "new", "topic": "new"},
		invocationContract: &core.SubWorkflowContract{InputPolicy: core.InputPolicyInlineInheritParentInputs},
		iterationOwnedKeys: map[string]bool{"topic": true},
	}
	iter := map[string]interface{}{"mode": "old", "topic": "arg"}
	e.syncIterationInputs(iter)
	assert.Equal(t, map[string]interface{}{"mode": "new", "topic": "arg"}, iter)
}

func TestInlineBodyInputs_DeclaredInputsTypeTheArgsAndFillTheRest(t *testing.T) {
	t.Parallel()
	declared := map[string]*reliantv1.Input{
		"count": {Type: "integer"},
		"tone":  {Type: "string", Config: &reliantv1.Input_StringInput{StringInput: &reliantv1.StringInputConfig{Default: stringPointer("plain")}}},
		"topic": {Type: "string", Config: &reliantv1.Input_StringInput{StringInput: &reliantv1.StringInputConfig{Default: stringPointer("unused")}}},
	}
	inputs, owned := InlineBodyInputs(map[string]interface{}{"topic": "outer"}, map[string]interface{}{"count": float64(2)}, declared)
	assert.EqualValues(t, 2, inputs["count"])
	_, isFloat := inputs["count"].(float64)
	assert.False(t, isFloat, "a JSON number becomes the declared integer")
	assert.Equal(t, "plain", inputs["tone"])
	assert.Equal(t, "outer", inputs["topic"], "a declared default never hides an inherited value")
	assert.False(t, owned["topic"])
}
