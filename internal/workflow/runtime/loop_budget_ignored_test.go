// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/workflow/model"
)

func (s *MachineBlipRunSuite) runCapped(yaml, child string, legacy bool) (*WorkflowResult, error) {
	e, _, input := s.setupYAML("chat-ignored-cap", yaml, true,
		func(context.Context, map[string]interface{}, int) (map[string]interface{}, error) {
			return gatePassed(), nil
		})
	if child != "" {
		e.workflowYAMLs["capped-child"] = child
	}
	if legacy {
		e.env.OnGetVersion(unknownCapArgChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	e.env.ExecuteWorkflow(DynamicWorkflow, input)
	s.Require().True(e.env.IsWorkflowCompleted())
	if err := e.env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var result WorkflowResult
	s.Require().NoError(e.env.GetWorkflowResult(&result))
	return &result, nil
}

// A cap whose template gives null, an input nobody set, is no cap, as for a
// workflow another runs; one that gives text is refused.
func (s *MachineBlipRunSuite) TestTemplatedCapWithNoValue() {
	const def = `
name: agent
entry: [work]
nodes:
  - id: work
    type: loop
    while: iter.iteration < 2
    budget: {max_minutes: "{{ %s }}"}
    inline:
      entry: [c]
      nodes: [{id: c, type: compute, outputs: {n: "{{ iter.iteration }}"}}]
outputs: {turns: "{{ nodes.work._iterations }}"}
`
	inputs := map[string]interface{}{"minutes": nil, "blank": ""}
	for _, expr := range []string{"inputs.minutes", "inputs.blank"} {
		wf, err := ResolveAndParseWorkflow([]byte(fmt.Sprintf(def, expr)), inputs, nil)
		s.Require().NoError(err, "a run resolves its definition's templates before it parses it")
		s.Equal("{{ "+expr+" }}", model.CelIntExpr(model.GetLoopArgs(wf.GetNodes()[0]).GetBudget().GetMaxMinutes()))
	}

	result, err := s.runCapped(fmt.Sprintf(def, "null"), "", false)
	s.Require().NoError(err)
	s.EqualValues(2, result.Outputs["turns"])

	_, err = s.runCapped(fmt.Sprintf(def, "''"), "", false)
	s.ErrorContains(err, `budget.max_minutes must be a number (0 for no cap), got ""`)
}

// An agent step whose workflow is picked at run time is checked then: a cap
// the picked workflow does not take is refused, never ignored.
func (s *MachineBlipRunSuite) TestPickedWorkflowRefusesACapItDoesNotTake() {
	const root = `
name: agent
entry: [pick]
nodes:
  - id: pick
    type: compute
    outputs: {ref: "{{ 'capped-child' }}"}
  - id: fix
    %s
    ref: "{{ nodes.pick.ref }}"
    args: %s
edges: [{from: pick, default: fix}]
`
	const child = `
name: capped-child
inputs:
  max_minutes: {type: integer, default: 0}
entry: [c]
nodes: [{id: c, type: compute, outputs: {got: "{{ %s }}"}}]
`
	kinds := map[string]string{
		"workflow":      "type: workflow",
		"loop":          "type: loop\n    while: iter.iteration < 1",
		"parallel loop": "type: loop\n    parallel: true\n    items: \"{{ [1] }}\"\n    on_failure: fail_all",
	}
	for kind, node := range kinds {
		for args, refused := range map[string]string{
			"{max_cost: 5}":              "max_cost",
			"{max_tool_calls: 5}":        "max_tool_calls",
			"{budget: {max_minutes: 5}}": "budget",
			"{max_minutes: 5}":           "",
			"{max_turns: 5, extra: 1}":   "",
		} {
			_, err := s.runCapped(fmt.Sprintf(root, node, args), fmt.Sprintf(child, "1"), false)
			if refused == "" {
				s.NoError(err, "%s %s", kind, args)
				continue
			}
			s.ErrorContains(err, fmt.Sprintf(`workflow "capped-child" has no input %q`, refused), "%s %s", kind, args)
		}
		_, err := s.runCapped(fmt.Sprintf(root, node, "{max_cost: 5}"), fmt.Sprintf(child, "inputs.max_cost"), false)
		s.NoError(err, "%s: the workflow reads it without declaring it", kind)

		_, err = s.runCapped(fmt.Sprintf(root, node, "{max_cost: 5}"), fmt.Sprintf(child, "1"), true)
		s.NoError(err, "%s: a history recorded before the check ran on", kind)
	}
}
