// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A `workflow:` node's own `outcome:` is a declaration of the body it sits
// in, as one at the top level is of the run (workflow.go stamps every type).
// The executor and the child's failure scope read the same verdict, so the
// child's on_failure and the parent's record never disagree.
func TestChildOutcomeAWorkflowNodesOwnDeclarationIsItsBodys(t *testing.T) {
	t.Parallel()
	wf, err := LoadWorkflow([]byte(`{
  "name": "outcome-scope",
  "entry": ["nested"],
  "nodes": [{
    "id": "nested",
    "type": "workflow",
    "workflow": {"ref": {"literal": "builtin://agent"}},
    "outcome": "failure"
  }]
}`))
	require.NoError(t, err)
	e := &InlineWorkflowExecutor{childFailure: &childFailureScope{}}
	e.noteOutcome(wf.GetNodes()[0])
	assert.Equal(t, model.OutcomeFailure, e.outcome)
	assert.Equal(t, "nested", e.outcomeNode)
	assert.Equal(t, e.outcome, e.childFailure.outcome, "the failure scope reads the same verdict")
	assert.Equal(t, e.outcomeNode, e.childFailure.outcomeNode)
}

func TestChildOutcomeInlineBodyDoesNotSettleAnIndependentVerdict(t *testing.T) {
	t.Parallel()
	e := &InlineWorkflowExecutor{
		invocationContract: &core.SubWorkflowContract{LoadStrategy: core.LoadStrategyInlineEmbedded},
		outcome:            model.OutcomeFailure,
		outcomeNode:        "failed",
	}
	// No workflow context: settling an inline body must neither record an
	// activity nor propagate a failure belonging to a separate child run.
	require.NoError(t, e.settleDeclaredOutcome())
}
