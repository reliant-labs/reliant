// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A run's node attempts (step_executions) and the run list. The run, trigger,
// chat and run-tool areas and the activity wrapper all name these in their
// store roles, so they ride with the by-id reads. Each runs on the ctx it is
// given, so a step row written inside a transaction joins it.

// CreateStepExecution records one step attempt (store.InsertStepExecution).
// A nil row is refused before any query.
func (r Reads) CreateStepExecution(ctx context.Context, exec *core.StepExecution) error {
	if r.stepExecutions == nil {
		return ErrNoDatabase
	}
	if exec == nil {
		return fmt.Errorf("step execution cannot be nil")
	}
	return r.stepExecutions.InsertStepExecution(ctx, exec)
}

// ListRunNodeExecutions returns bounded diagnostics for one workflow subtree.
func (r Reads) ListRunNodeExecutions(ctx context.Context, workflowID string, limit int) ([]*core.StepExecution, error) {
	if r.stepExecutions == nil {
		return nil, ErrNoDatabase
	}
	return r.stepExecutions.ListRunNodeExecutions(ctx, workflowID, limit)
}

// SumRunCommandUsage is what the commands of one workflow subtree used together.
func (r Reads) SumRunCommandUsage(ctx context.Context, workflowID string) (commandusage.Usage, error) {
	if r.stepExecutions == nil {
		return commandusage.Usage{}, ErrNoDatabase
	}
	return r.stepExecutions.SumRunCommandUsage(ctx, workflowID)
}

// GetBasicStepExecutionsForChat is a chat's step executions without their
// output.
func (r Reads) GetBasicStepExecutionsForChat(ctx context.Context, chatID string) ([]*core.ChatStepExecution, error) {
	if r.stepExecutions == nil {
		return nil, ErrNoDatabase
	}
	return r.stepExecutions.ListBasicChatStepExecutions(ctx, chatID)
}

// GetStepExecutionsForChat is the FULL view: output only for user-facing
// activities. model.InternalActivities crosses into SQL here and only here.
func (r Reads) GetStepExecutionsForChat(ctx context.Context, chatID string) ([]*core.ChatStepExecution, error) {
	if r.stepExecutions == nil {
		return nil, ErrNoDatabase
	}
	return r.stepExecutions.ListChatStepExecutions(ctx, chatID, model.InternalActivities)
}

// ListRuns is the cross-cutting run list, scoped to filters.UserID
// (store.ListRuns).
func (r Reads) ListRuns(ctx context.Context, filters core.RunListFilters) ([]*core.RunListItem, bool, error) {
	if r.runLists == nil {
		return nil, false, ErrNoDatabase
	}
	return r.runLists.ListRuns(ctx, filters)
}
