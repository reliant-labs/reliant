// Copyright (c) 2026 Reliant Labs
package temporal

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/orm"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

// WithDeleteClosures fences admission against account deletion and saves
// authoritative closure across requests. All server roles use this decorator,
// including the reconciler: visibility is never closure evidence.
func WithDeleteClosures(c client.Client, db orm.Context) client.Client {
	return &deleteClosureClient{Client: c, db: db}
}

type deleteClosureClient struct {
	client.Client
	db orm.Context
}

// Unwrap lets the worker reach the SDK client through the decorator.
func (c *deleteClosureClient) Unwrap() client.Client { return c.Client }

// admission holds the workflow row across the Temporal call. Deletion takes
// the same lock before installing its durable fence. An uncertain RPC keeps
// the fence; a reset that won the lock first is checked by deletion afterwards.
func (c *deleteClosureClient) admission(ctx context.Context, id string, call func(context.Context) error) error {
	var admissionErr error
	err := c.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// Match both account scopes used by deletion, in a stable order. A
		// retained conversation may resume only after its deletion attempt exits.
		var owners []string
		if err := c.db.Bun().NewRaw(`SELECT owner FROM (
    SELECT c.user_id AS owner FROM workflows w JOIN chats c ON c.id = w.chat_id WHERE w.id = ?0
    UNION SELECT p.user_id FROM workflows w JOIN chats c ON c.id = w.chat_id JOIN projects p ON p.id = c.project_id WHERE w.id = ?0
  ) owners ORDER BY owner`, id).Scan(ctx, &owners); err != nil {
			return err
		}
		for _, owner := range owners {
			if _, err := c.db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, owner).Exec(ctx); err != nil {
				return err
			}
		}
		result, err := c.db.Bun().NewRaw(`SELECT id FROM workflows WHERE id = ? FOR UPDATE`, id).Exec(ctx)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if len(owners) > 0 && count == 0 {
			return errors.New("workflow was deleted")
		}
		// Invalidate the evidence and release the fence in the same transaction as
		// restart. Even an uncertain restart must be checked again by deletion.
		if _, err := c.db.Bun().NewRaw(`DELETE FROM workflow_delete_closures WHERE workflow_id = ?`, id).Exec(ctx); err != nil {
			return err
		}
		callErr := call(ctx)
		// Commit invalidation even if Temporal returned an uncertain error.
		admissionErr = callErr
		return nil
	})
	if err != nil {
		return err
	}
	return admissionErr
}

func (c *deleteClosureClient) ResetWorkflowExecution(ctx context.Context, req *workflowservice.ResetWorkflowExecutionRequest) (resp *workflowservice.ResetWorkflowExecutionResponse, err error) {
	err = c.admission(ctx, req.GetWorkflowExecution().GetWorkflowId(), func(ctx context.Context) error {
		resp, err = c.Client.ResetWorkflowExecution(ctx, req)
		return err
	})
	return
}

func (c *deleteClosureClient) ExecuteWorkflow(ctx context.Context, opts client.StartWorkflowOptions, workflow interface{}, args ...interface{}) (run client.WorkflowRun, err error) {
	err = c.admission(ctx, opts.ID, func(ctx context.Context) error {
		run, err = c.Client.ExecuteWorkflow(ctx, opts, workflow, args...)
		return err
	})
	return
}

func (c *deleteClosureClient) TerminateWorkflow(ctx context.Context, id, runID, reason string, details ...interface{}) error {
	// Only account/chat deletion installs a fence. Ordinary terminate must
	// continue to allow a user to resume an interrupted run.
	if reason != "The chat is being deleted" {
		return c.Client.TerminateWorkflow(ctx, id, runID, reason, details...)
	}
	var closureErr error
	err := c.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := c.db.Bun().NewRaw(`SELECT id FROM workflows WHERE id = ? FOR UPDATE`, id).Exec(ctx); err != nil {
			return err
		}
		if _, err := c.db.Bun().NewRaw(`INSERT INTO workflow_delete_closures (workflow_id) SELECT id FROM workflows WHERE id = ? ON CONFLICT DO NOTHING`, id).Exec(ctx); err != nil {
			return err
		}
		closureErr = c.verifyTermination(ctx, id, runID, reason, details...)
		return nil
	})
	if err != nil {
		return err
	}
	return closureErr
}

func (c *deleteClosureClient) verifyTermination(ctx context.Context, id, runID, reason string, details ...interface{}) error {
	var missing *serviceerror.NotFound
	err := c.Client.TerminateWorkflow(ctx, id, runID, reason, details...)
	if err != nil && !errors.As(err, &missing) {
		return err
	}
	desc, err := c.Client.DescribeWorkflowExecution(ctx, id, "")
	if err != nil && !errors.As(err, &missing) {
		return err
	}
	if err == nil && (desc.GetWorkflowExecutionInfo() == nil || desc.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_RUNNING || desc.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED) {
		return errors.New("workflow is still open after termination")
	}
	_, err = c.db.Bun().NewRaw(`UPDATE workflow_delete_closures SET verified = true WHERE workflow_id = ?`, id).Exec(ctx)
	return err
}
