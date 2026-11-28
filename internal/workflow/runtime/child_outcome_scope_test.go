// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChildOutcomeStructuralDeclarationDoesNotEscapeItsBody(t *testing.T) {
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
	assert.Empty(t, e.outcome)
	assert.Empty(t, e.outcomeNode)
	assert.Empty(t, e.childFailure.outcome)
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
