// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
	"github.com/reliant-labs/reliant/internal/preset"
	workflow_constants "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func policyInput(read []string, write, from string) map[string]interface{} {
	return mempolicy.Policy{Read: read, Write: write}.Input(from)
}

// First set wins: the preset, then the workflow's own `memory:`, then the
// parent run's, then general.
func TestMemoryPolicyPrecedence(t *testing.T) {
	gtm := &reliantv1.WorkflowMemory{Namespace: "gtm"}
	presetPolicy := policyInput([]string{"routine"}, "routine", mempolicy.FromPreset)
	parent := map[string]interface{}{mempolicy.InputKey: policyInput([]string{"pr-review", "general"}, "pr-review", mempolicy.FromWorkflow)}
	for _, tc := range []struct {
		name     string
		child    map[string]interface{}
		declared *reliantv1.WorkflowMemory
		parent   map[string]interface{}
		want     types.RunMemoryPolicy
	}{
		{name: "preset beats the workflow and the parent", child: map[string]interface{}{mempolicy.InputKey: presetPolicy}, declared: gtm, parent: parent,
			want: types.RunMemoryPolicy{Read: []string{"routine"}, Write: "routine", From: mempolicy.FromPreset}},
		{name: "workflow beats the parent", child: map[string]interface{}{}, declared: gtm, parent: parent,
			want: types.RunMemoryPolicy{Read: []string{"gtm", "general"}, Write: "gtm", From: mempolicy.FromWorkflow}},
		{name: "a child declaring nothing inherits", child: map[string]interface{}{}, parent: parent,
			want: types.RunMemoryPolicy{Read: []string{"pr-review", "general"}, Write: "pr-review", From: mempolicy.FromInherited}},
		{name: "nothing anywhere is general", child: map[string]interface{}{}, parent: map[string]interface{}{},
			want: types.RunMemoryPolicy{Read: []string{"general"}, Write: "general", From: mempolicy.FromDefault}},
		{name: "a malformed parent value is not inherited", child: map[string]interface{}{}, parent: map[string]interface{}{mempolicy.InputKey: "gtm"},
			want: types.RunMemoryPolicy{Read: []string{"general"}, Write: "general", From: mempolicy.FromDefault}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			propagateMemoryPolicy(tc.parent, tc.child, tc.declared)
			require.Equal(t, &tc.want, MemoryPolicy(tc.child))
		})
	}
}

// The root run: a preset the launcher applied stays; otherwise the
// workflow's own; an inherited value (a run started for a parent) yields to
// the workflow's own; continue-as-new keeps what the run resolved.
func TestApplyWorkflowMemoryPolicyAtTheRoot(t *testing.T) {
	gtm := &reliantv1.WorkflowMemory{Namespace: "gtm"}

	fromPreset := map[string]interface{}{mempolicy.InputKey: policyInput([]string{"seo"}, "seo", mempolicy.FromPreset)}
	applyWorkflowMemoryPolicy(fromPreset, gtm)
	require.Equal(t, "seo", MemoryPolicy(fromPreset).Write)

	inherited := map[string]interface{}{mempolicy.InputKey: policyInput([]string{"seo"}, "seo", mempolicy.FromInherited)}
	applyWorkflowMemoryPolicy(inherited, gtm)
	require.Equal(t, "gtm", MemoryPolicy(inherited).Write)

	keptInherited := map[string]interface{}{mempolicy.InputKey: policyInput([]string{"seo"}, "seo", mempolicy.FromInherited)}
	applyWorkflowMemoryPolicy(keptInherited, nil)
	require.Equal(t, "seo", MemoryPolicy(keptInherited).Write)

	// Continue-as-new hands the resolved inputs over; resolving again with
	// the same workflow changes nothing.
	resolved := map[string]interface{}{}
	applyWorkflowMemoryPolicy(resolved, gtm)
	again := map[string]interface{}{mempolicy.InputKey: resolved[mempolicy.InputKey]}
	applyWorkflowMemoryPolicy(again, gtm)
	require.Equal(t, MemoryPolicy(resolved), MemoryPolicy(again))

	bogus := map[string]interface{}{mempolicy.InputKey: map[string]interface{}{"write": "GTM"}}
	applyWorkflowMemoryPolicy(bogus, nil)
	require.NotContains(t, bogus, mempolicy.InputKey, "a malformed value is dropped")
}

// The policy survives the structpb round trip workflow inputs take through
// Temporal and continue-as-new.
func TestMemoryPolicySurvivesStructpb(t *testing.T) {
	inputs := map[string]interface{}{mempolicy.InputKey: policyInput([]string{"gtm", "general"}, "gtm", mempolicy.FromPreset)}
	s, err := structpb.NewStruct(inputs)
	require.NoError(t, err)
	require.Equal(t, &types.RunMemoryPolicy{Read: []string{"gtm", "general"}, Write: "gtm", From: mempolicy.FromPreset}, MemoryPolicy(s.AsMap()))
}

// A preset's `memory:` reaches a spawned or called child's inputs at the top
// level, whichever group the preset targets.
func TestMergePresetParamsPutsMemoryPolicyAtTheTop(t *testing.T) {
	p, err := preset.ParsePreset([]byte("name: gtm\ntag: agent\nparams: {temperature: 0.2}\nmemory: {namespace: gtm}\n"), "gtm")
	require.NoError(t, err)
	sub := map[string]interface{}{}
	mergePresetParams(sub, "Reviewer", p.InputParams())
	require.Equal(t, "gtm", MemoryPolicy(sub).Write)
	require.NotContains(t, sub["Reviewer"], mempolicy.InputKey)
}

func TestMemoryPolicyInputIsRuntimeInjected(t *testing.T) {
	require.True(t, workflow_constants.RuntimeInjectedInputs[mempolicy.InputKey],
		"a run's memory policy is never validated as a workflow param")
}

// A workflow's `memory:` reaches its call_llm turns, inline sub-workflow and
// loop bodies included: an inline body is part of its workflow and runs on
// its inputs.
// (A workflow run by ref that declares its own is TestMemoryPolicyPrecedence's
// "workflow beats the parent".)
func TestMemoryPolicyReachesCallLLMThroughNesting(t *testing.T) {
	var suite SpawnBackgroundE2ESuite
	env := suite.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(t, env, nil)
	registerAmbientWorkflow(t, env, `
name: memory-nested
memory: {namespace: gtm}
entry: [root_turn, inline_body, iterations]
nodes:
  - id: root_turn
    type: call_llm
  - id: inline_body
    type: workflow
    inline:
      entry: [turn]
      nodes:
        - id: turn
          type: call_llm
  - id: iterations
    type: loop
    items: '{{["one"]}}'
    while: iter.index < 1
    inline:
      entry: [turn]
      nodes:
        - id: turn
          type: call_llm
`)
	env.ExecuteWorkflow(DynamicWorkflow, spawnE2EWorkflowInput("memory-nested"))
	require.NoError(t, env.GetWorkflowError())
	got := map[string]types.RunMemoryPolicy{}
	for _, rtx := range e.callLLMRuntimes {
		require.NotNil(t, rtx.MemoryPolicy, rtx.NodePath)
		got[rtx.NodePath] = *rtx.MemoryPolicy
	}
	gtm := []string{"gtm", "general"}
	require.Equal(t, map[string]types.RunMemoryPolicy{
		"root_turn":        {Read: gtm, Write: "gtm", From: mempolicy.FromWorkflow},
		"inline_body.turn": {Read: gtm, Write: "gtm", From: mempolicy.FromWorkflow},
		"iterations.turn":  {Read: gtm, Write: "gtm", From: mempolicy.FromWorkflow},
	}, got)
}

// A workflow declaring nothing runs its turns on general.
func TestMemoryPolicyDefaultsToGeneral(t *testing.T) {
	var suite SpawnBackgroundE2ESuite
	env := suite.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(t, env, nil)
	registerAmbientWorkflow(t, env, "name: plain\nentry: [turn]\nnodes:\n  - id: turn\n    type: call_llm\n")
	env.ExecuteWorkflow(DynamicWorkflow, spawnE2EWorkflowInput("plain"))
	require.NoError(t, env.GetWorkflowError())
	require.Len(t, e.callLLMRuntimes, 1)
	require.Equal(t, &types.RunMemoryPolicy{Read: []string{"general"}, Write: "general", From: mempolicy.FromDefault}, e.callLLMRuntimes[0].MemoryPolicy)
}
