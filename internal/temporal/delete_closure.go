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
 return c.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
  if _, err := c.db.Bun().NewRaw(`SELECT id FROM workflows WHERE id = ? FOR UPDATE`, id).Exec(ctx); err != nil { return err }
  var fenced bool
  if err := c.db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM workflow_delete_closures WHERE workflow_id = ?)`, id).Scan(ctx, &fenced); err != nil { return err }
  if fenced { return errors.New("workflow is being deleted") }
  return call(ctx)
 })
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
 if reason != "The chat is being deleted" { return c.Client.TerminateWorkflow(ctx, id, runID, reason, details...) }
 if err := c.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
  if _, err := c.db.Bun().NewRaw(`SELECT id FROM workflows WHERE id = ? FOR UPDATE`, id).Exec(ctx); err != nil { return err }
  _, err := c.db.Bun().NewRaw(`INSERT INTO workflow_delete_closures (workflow_id) SELECT id FROM workflows WHERE id = ? ON CONFLICT DO NOTHING`, id).Exec(ctx)
  return err
 }); err != nil { return err }
 var missing *serviceerror.NotFound
 err := c.Client.TerminateWorkflow(ctx, id, runID, reason, details...)
 if err != nil && !errors.As(err, &missing) { return err }
 desc, err := c.Client.DescribeWorkflowExecution(ctx, id, "")
 if err != nil && !errors.As(err, &missing) { return err }
 if err == nil && (desc.GetWorkflowExecutionInfo() == nil || desc.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_RUNNING || desc.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED) {
  return errors.New("workflow is still open after termination")
 }
 _, err = c.db.Bun().NewRaw(`UPDATE workflow_delete_closures SET verified = true WHERE workflow_id = ?`, id).Exec(ctx)
 return err
}
