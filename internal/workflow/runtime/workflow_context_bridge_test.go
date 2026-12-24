// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/workflow/model"
)

func TestWorkflowContextToTyped(t *testing.T) {
	t.Parallel()
	t.Run("maps all known fields", func(t *testing.T) {
		ctx := map[string]interface{}{
			workflowContextKeyID:           "wf-123",
			workflowContextKeyName:         "test-workflow",
			workflowContextKeyPath:         "/tmp/worktree",
			workflowContextKeyBranch:       "feature/test",
			workflowContextKeyMode:         "auto",
			workflowContextKeyRunID:        "run-456",
			workflowContextKeyWorktreePath: "/tmp/worktree",
			workflowContextKeyChatID:       "chat-abc",
			workflowContextKeyInputs: map[string]interface{}{
				"thread": "main",
			},
		}

		typed := workflowContextToTyped(ctx)

		assert.Equal(t, "wf-123", typed.ID)
		assert.Equal(t, "test-workflow", typed.Name)
		assert.Equal(t, "chat-abc", typed.ChatID, "the run's own page is /workflows/runs/<chat_id>")
		assert.Equal(t, "/tmp/worktree", typed.Path)
		assert.Equal(t, "feature/test", typed.Branch)
		assert.Equal(t, "auto", typed.Mode)
		assert.Equal(t, "run-456", typed.RunID)
		assert.Equal(t, "/tmp/worktree", typed.WorktreePath)
	})

	t.Run("nil map returns empty typed context", func(t *testing.T) {
		typed := workflowContextToTyped(nil)
		assert.NotNil(t, typed)
		assert.Equal(t, "", typed.ID)
		assert.Equal(t, "", typed.Name)
		assert.Equal(t, "", typed.Path)
		assert.Equal(t, "", typed.Branch)
		assert.Equal(t, "", typed.Mode)
		assert.Equal(t, "", typed.RunID)
		assert.Equal(t, "", typed.WorktreePath)
	})

	t.Run("non-string values are ignored", func(t *testing.T) {
		ctx := map[string]interface{}{
			workflowContextKeyID:           123,
			workflowContextKeyName:         true,
			workflowContextKeyPath:         []string{"not", "string"},
			workflowContextKeyBranch:       map[string]interface{}{"x": "y"},
			workflowContextKeyMode:         1.23,
			workflowContextKeyRunID:        nil,
			workflowContextKeyWorktreePath: false,
		}

		typed := workflowContextToTyped(ctx)

		assert.Equal(t, "", typed.ID)
		assert.Equal(t, "", typed.Name)
		assert.Equal(t, "", typed.Path)
		assert.Equal(t, "", typed.Branch)
		assert.Equal(t, "", typed.Mode)
		assert.Equal(t, "", typed.RunID)
		assert.Equal(t, "", typed.WorktreePath)
	})
}

// workflow.continuation comes from the run's execution context, which only
// SendMessage marks (a reply after the chat's previous run closed). Every
// context the run derives keeps it: it says how the run started, not where in
// the graph a scope runs. A launch's context leaves it false.
func TestWorkflowContinuationFollowsTheExecutionContext(t *testing.T) {
	t.Parallel()
	reply := NewExecutionContext("wf-1", "chat-1", "builtin://daily-brief", "wf-1")
	reply.Continuation = true
	launch := NewExecutionContext("wf-1", "chat-1", "builtin://daily-brief", "wf-1")

	typed := func(ec *ExecutionContext) *model.WorkflowContext {
		return workflowContextToTyped(buildWorkflowContext("wf-1", "builtin://daily-brief", "chat-1", map[string]interface{}{}, ec))
	}
	assert.True(t, typed(reply).Continuation)
	assert.False(t, typed(launch).Continuation)
	assert.False(t, typed(nil).Continuation, "no execution context is not a continuation")

	for name, derived := range map[string]*ExecutionContext{
		"clone":          reply.Clone(),
		"loop iteration": reply.ForIteration(2, false),
		"inline child":   reply.ForChild("qa", model.ThreadModeInherit, "builtin://autopilot-agent", false),
		"child workflow": reply.ForChildWorkflow("wf-2", "qa", model.ThreadModeNew, "builtin://autopilot-agent", false),
	} {
		assert.True(t, typed(derived).Continuation, "%s keeps workflow.continuation", name)
	}
	assert.False(t, typed(launch.ForChild("qa", model.ThreadModeInherit, "x", false)).Continuation)

	// The map form is what template contexts carry; a non-bool is ignored.
	assert.True(t, workflowContextToTyped(map[string]interface{}{workflowContextKeyContinuation: true}).Continuation)
	assert.False(t, workflowContextToTyped(map[string]interface{}{workflowContextKeyContinuation: "true"}).Continuation)
}
