// Copyright (c) 2026 Reliant Labs

// Package purgedruns ends the executions that outlive their deleted run.
//
// Deleting an account, a project or a chat ends its runs first and then
// deletes their rows. Which runs to end is read from those rows, and a row can
// say "ended" over an execution that Temporal still has open: its worker was
// lost, or the run was started again and its new row write never landed. Such
// an execution goes on with nothing left here that names it, for as long as
// two weeks (workflow.WorkflowExecutionTimeout).
//
// Every deletion records the runs it deletes in purged_workflows. So a pass
// goes the other way round: it lists what Temporal has open and ends what that
// table names. The list may lag or be cut short. The next pass lists again.
//
// ── A RUN THAT IS WANTED IS NEVER ENDED ───────────────────────────────
//
// A chat's id can come from what its client sent, so a deleted id can be
// created again. An id that has a row in workflows is therefore left alone.
// That is enough without comparing times, because of two orders:
//
//   - every start commits the run's row before it asks Temporal for the
//     execution (launch.Launcher, and the chat handlers, which start only runs
//     that have a row);
//   - a pass reads the rows after it listed the executions. One it found open
//     without a row lost its row to a deletion.
//
// And it ends the very execution it listed, by its Temporal run id, never
// whatever runs under the id by then.
//
// ── A CHAT DELETED ON ITS OWN ─────────────────────────────────────────
//
// Deleting one chat asks its run to cancel and deletes the rows at once,
// without waiting. If the run is still in its finally: steps then, a pass ends
// it there. A step that begins after the deletion finds no chat and is refused
// anyway, and a command already on its machine finishes. What is lost is a
// command that was waiting for its machine to come back, and the carry the run
// would have saved for its trigger.
//
//forge:exclude-contract: one concrete Sweeper over consumer-declared seams (Temporal's list and terminate, the record), driven by internal/app's PurgedRuns; no second implementation to substitute
package purgedruns

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow"
)

const (
	// Interval is how often a worker makes a pass. Every worker makes its own:
	// two that find the same execution end it once.
	Interval = time.Minute
	// passTimeout bounds one pass.
	passTimeout = 30 * time.Second
	// terminateTimeout bounds ending one execution, so that one which does not
	// answer leaves time for the others.
	terminateTimeout = 5 * time.Second
	// pageSize is how many executions Temporal is asked for at once. It may
	// return fewer and say that there are more. All that are open at a time are
	// expected to fit in one page.
	pageSize = 1000

	openRunsQuery = `WorkflowType = "` + workflow.WorkflowDynamic + `" AND ExecutionStatus = "Running"`

	terminateReason = "The run's chat was deleted"
)

// Temporal lists executions and ends one. client.Client satisfies it.
type Temporal interface {
	ListWorkflow(ctx context.Context, request *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
	TerminateWorkflow(ctx context.Context, workflowID, runID, reason string, details ...interface{}) error
}

// Records says which runs were deleted. store.WorkflowExtStore satisfies it.
type Records interface {
	// ListPurgedWorkflowIDs is those of ids that a deletion recorded and that
	// have no workflows row.
	ListPurgedWorkflowIDs(ctx context.Context, ids []string) ([]string, error)
}

// Deps are what a Sweeper works on; both are required.
type Deps struct {
	Temporal Temporal
	Records  Records
}

// Sweeper ends the open executions of deleted runs.
type Sweeper struct{ deps Deps }

// New returns a Sweeper over deps.
func New(deps Deps) (*Sweeper, error) {
	switch {
	case deps.Temporal == nil:
		return nil, errors.New("purgedruns: Deps.Temporal is required")
	case deps.Records == nil:
		return nil, errors.New("purgedruns: Deps.Records is required")
	}
	return &Sweeper{deps: deps}, nil
}

// Run makes a pass, then one every Interval, until ctx ends.
func (s *Sweeper) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		_ = observe.RunRoot(ctx, "worker.purged_runs", func(ctx context.Context) error {
			passCtx, cancel := context.WithTimeout(ctx, passTimeout)
			defer cancel()
			ended, err := s.Pass(passCtx)
			if err != nil && ctx.Err() == nil {
				logging.ErrorContext(ctx, "purged runs: the pass did not finish; the next one lists again", "ended", ended, "error", err)
			}
			return err
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Pass lists the open runs once, page by page, and ends those that were
// deleted. Each page is dealt with before the next is asked for, so a pass cut
// short has ended what it found. It returns how many it ended.
func (s *Sweeper) Pass(ctx context.Context) (int, error) {
	var (
		ended  int
		failed []error
		token  []byte
	)
	for {
		page, err := s.deps.Temporal.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
			PageSize: pageSize, NextPageToken: token, Query: openRunsQuery,
		})
		if err != nil {
			return ended, errors.Join(append(failed, fmt.Errorf("list the open runs: %w", err))...)
		}
		n, err := s.endPurged(ctx, page)
		ended += n
		if err != nil {
			failed = append(failed, err)
		}
		if token = page.GetNextPageToken(); len(token) == 0 {
			return ended, errors.Join(failed...)
		}
	}
}

// endPurged ends the executions of one page whose run was deleted. One that
// cannot be ended does not keep the others from being tried.
func (s *Sweeper) endPurged(ctx context.Context, page *workflowservice.ListWorkflowExecutionsResponse) (int, error) {
	open := make(map[string]string, len(page.GetExecutions()))
	ids := make([]string, 0, len(page.GetExecutions()))
	for _, e := range page.GetExecutions() {
		if e.GetStatus() != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING || e.GetExecution().GetRunId() == "" {
			continue
		}
		id := e.GetExecution().GetWorkflowId()
		open[id] = e.GetExecution().GetRunId()
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	purged, err := s.deps.Records.ListPurgedWorkflowIDs(ctx, ids)
	if err != nil {
		return 0, err
	}
	var (
		ended  int
		failed []error
	)
	for _, id := range purged {
		closed, err := s.end(ctx, id, open[id])
		switch {
		case err != nil:
			failed = append(failed, fmt.Errorf("end run %s (%s): %w", id, open[id], err))
		case closed:
			ended++
			logging.WarnContext(ctx, "purged runs: ended an execution whose run was deleted", "workflow_id", id, "temporal_run_id", open[id])
		}
	}
	return ended, errors.Join(failed...)
}

// end terminates one execution and reports whether it was still open.
func (s *Sweeper) end(ctx context.Context, workflowID, runID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, terminateTimeout)
	defer cancel()
	err := s.deps.Temporal.TerminateWorkflow(ctx, workflowID, runID, terminateReason)
	var gone *serviceerror.NotFound
	if errors.As(err, &gone) {
		// It closed since it was listed, or went on under a new run id, which
		// the next pass lists.
		return false, nil
	}
	return err == nil, err
}
