// Copyright (c) 2026 Reliant Labs
package runtime

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A run's memory policy (MEMORY_DESIGN.md §3.6) says which namespaces of the
// person's memory its turns draw on and file into. Like the provider
// preference it is a fact about the run, carried in one runtime input
// (mempolicy.InputKey) and resolved where a run's inputs are assembled, first
// set wins:
//
//  1. the preset the run was started with (its `memory:`, written into the
//     run's inputs with its params);
//  2. the workflow's own `memory:`;
//  3. the run it was spawned or called from;
//  4. nothing: general.
//
// Unlike the ambient-memory exclusion this is not a latch: a child that
// declares its own policy uses it. Namespaces are relevance, never access.
//
// call_llm records the policy of a thread's first turn as the thread's
// (memory_thread_policies), and every later read of that thread's memory
// follows the record, so a resumed or recovered run that lost its inputs
// keeps its namespaces.

// workflowMemoryPolicy is a workflow's `memory:` block resolved; ok is false
// when it declares none or an invalid one (validation refuses those).
func workflowMemoryPolicy(declared *reliantv1.WorkflowMemory) (mempolicy.Policy, bool) {
	if declared == nil {
		return mempolicy.Policy{}, false
	}
	pol, err := mempolicy.ResolvePolicy(mempolicy.PolicySpec{
		Namespace: declared.GetNamespace(), Read: declared.GetRead(), Write: declared.GetWrite(),
	})
	if err != nil || (declared.GetNamespace() == "" && declared.GetWrite() == "" && len(declared.GetRead()) == 0) {
		return mempolicy.Policy{}, false
	}
	return pol, true
}

// applyWorkflowMemoryPolicy gives a run's inputs its workflow's own policy,
// unless a preset set one (or an earlier resolution of this same run did,
// carried across continue-as-new). An inherited policy yields to the
// workflow's own; a malformed one is dropped.
func applyWorkflowMemoryPolicy(inputs map[string]interface{}, declared *reliantv1.WorkflowMemory) {
	if inputs == nil {
		return
	}
	_, from, ok := mempolicy.FromInput(inputs[mempolicy.InputKey])
	if ok && from != mempolicy.FromInherited {
		return
	}
	if pol, declaredOK := workflowMemoryPolicy(declared); declaredOK {
		inputs[mempolicy.InputKey] = pol.Input(mempolicy.FromWorkflow)
		return
	}
	if !ok {
		delete(inputs, mempolicy.InputKey)
	}
}

// propagateMemoryPolicy resolves a child run's policy onto its input map:
// its preset's (already merged into child), else the child workflow's own
// `memory:`, else the parent run's, inherited. Call it LAST in child-input
// assembly, beside propagateProviderPreference.
func propagateMemoryPolicy(parent, child map[string]interface{}, declared *reliantv1.WorkflowMemory) {
	if child == nil {
		return
	}
	applyWorkflowMemoryPolicy(child, declared)
	if _, ok := child[mempolicy.InputKey]; ok {
		return
	}
	if pol, _, ok := mempolicy.FromInput(parent[mempolicy.InputKey]); ok {
		child[mempolicy.InputKey] = pol.Input(mempolicy.FromInherited)
	}
}

// MemoryPolicy is the memory policy a run with these inputs has, for its
// call_llm turns and its reliant/memory.* server actions (whose recall and
// remember read and file in exactly these namespaces): general when it
// carries none.
func MemoryPolicy(inputs map[string]interface{}) *types.RunMemoryPolicy {
	pol, from, ok := mempolicy.FromInput(inputs[mempolicy.InputKey])
	if !ok {
		pol, from = mempolicy.DefaultPolicy(), mempolicy.FromDefault
	}
	return &types.RunMemoryPolicy{Read: pol.Read, Write: pol.Write, From: from}
}
