// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// control-plane cp-merge, 2026-10-30: the reference, the validator and the
// scenario runner all said a `type: workflow` node's outputs are at
// nodes.<id>.outputs, but the runtime published them only flat. A workflow
// reading nodes.regen.?outputs.?result passed validation and every scenario,
// and read "error" on every live run. Both shapes now hold.

const workflowNodeOutputsRootYAML = `
name: agent
entry: [regen, inline]
daemon:
  id: daemon-1
nodes:
  - id: regen
    type: workflow
    ref: regen-child
  - id: inline
    type: workflow
    inline:
      entry: [c]
      nodes:
        - id: c
          type: compute
          outputs:
            result: "{{ 'inline-ok' }}"
      outputs:
        result: "{{ nodes.c.result }}"
outputs:
  ref_nested: "{{ nodes.regen.outputs.result }}"
  ref_flat: "{{ nodes.regen.result }}"
  ref_optional: "{{ nodes.regen.?outputs.?result.orValue('error') }}"
  inline_nested: "{{ nodes.inline.outputs.result }}"
  inline_flat: "{{ nodes.inline.result }}"
`

const workflowNodeOutputsChildYAML = `
name: regen-child
entry: [c]
nodes:
  - id: c
    type: compute
    outputs:
      result: "{{ 'no_drift' }}"
outputs:
  result: "{{ nodes.c.result }}"
`

func (s *MachineBlipRunSuite) TestWorkflowNodeOutputsAreNestedAndFlat() {
	e, _, input := s.setupYAML("chat-wf-outputs", workflowNodeOutputsRootYAML, true,
		func(context.Context, map[string]interface{}, int) (map[string]interface{}, error) {
			return gatePassed(), nil
		})
	e.workflowYAMLs["regen-child"] = workflowNodeOutputsChildYAML

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	var result WorkflowResult
	s.Require().NoError(e.env.GetWorkflowResult(&result))
	s.Equal("no_drift", result.Outputs["ref_nested"])
	s.Equal("no_drift", result.Outputs["ref_flat"])
	s.Equal("no_drift", result.Outputs["ref_optional"], "the shape cp-merge read")
	s.Equal("inline-ok", result.Outputs["inline_nested"])
	s.Equal("inline-ok", result.Outputs["inline_flat"])
}

// Only a run's root load describes the run; every later load of it (a ref
// child here) names the run, so a project definition it picks over a
// same-named account workflow is recorded on the run before any of its steps
// can resolve a secret.
func (s *MachineBlipRunSuite) TestRefChildLoadNamesTheRun() {
	e, _, input := s.setupYAML("chat-wf-child-load", workflowNodeOutputsRootYAML, true,
		func(context.Context, map[string]interface{}, int) (map[string]interface{}, error) {
			return gatePassed(), nil
		})
	e.workflowYAMLs["regen-child"] = workflowNodeOutputsChildYAML

	e.env.ExecuteWorkflow(DynamicWorkflow, input)
	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())

	var root, child []types.LoadWorkflowInput
	for _, in := range e.loadInputs {
		switch {
		case in.Root:
			root = append(root, in)
		case in.WorkflowName == "regen-child":
			child = append(child, in)
		}
	}
	s.Require().Len(root, 1)
	s.Empty(root[0].WorkflowID, "the root load is the run's own: it describes the run")
	s.Require().NotEmpty(child, "the ref child was loaded")
	for _, in := range child {
		s.Equal("default-test-workflow-id", in.WorkflowID, "a child load names the run it runs in")
	}
}
