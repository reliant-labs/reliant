// Copyright (c) 2026 Reliant Labs
package account

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/pkg/config"
)

// terminalRowTemporal models a worker lost after its terminal row write, before
// Temporal closes its execution. Accepting termination alone is not closure.
type terminalRowTemporal struct {
	open, keepOpen bool
	terminated     []string
	described      []string
	listed         int
}

func (c *terminalRowTemporal) ListWorkflow(_ context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	c.listed++
	response := &workflowservice.ListWorkflowExecutionsResponse{}
	if c.open && strings.Contains(req.Query, "'old-terminal-run'") {
		response.Executions = []*workflowpb.WorkflowExecutionInfo{{
			Execution: &commonpb.WorkflowExecution{WorkflowId: "old-terminal-run"},
			Status:    enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		}}
	}
	return response, nil
}

func (c *terminalRowTemporal) TerminateWorkflow(_ context.Context, id, _ string, _ string, _ ...interface{}) error {
	c.terminated = append(c.terminated, id)
	if !c.keepOpen {
		c.open = false
	}
	return nil
}

func (c *terminalRowTemporal) DescribeWorkflowExecution(_ context.Context, id, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.described = append(c.described, id)
	status := enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED
	if c.open {
		status = enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: status},
	}, nil
}

type terminalRowPlatform struct {
	stubControlPlane
	beforeDelete func()
}

func (p *terminalRowPlatform) DeleteCurrentUserAccount(ctx context.Context, jwt string) (*controlplane.AccountDeletionResult, error) {
	p.beforeDelete()
	return p.stubControlPlane.DeleteCurrentUserAccount(ctx, jwt)
}

// Exercise the real account selection and TerminateForDelete together: an old
// terminal row must not let deletion bypass a still-open Temporal execution.
func TestDeleteAccount_OldTerminalRowsRequireExecutionClosure(t *testing.T) {
	for _, status := range []core.WorkflowStatus{core.Completed(), core.Cancelled(), core.Failed()} {
		for _, keepOpen := range []bool{false, true} {
			name := status.Label() + "/closed"
			if keepOpen {
				name = status.Label() + "/still-open"
			}
			t.Run(name, func(t *testing.T) {
				env := storetest.New(t)
				ctx := t.Context()
				_, err := env.SQL.ExecContext(ctx, `INSERT INTO chats
					(id, user_id, project_id, title, created_at, updated_at, last_active)
					VALUES ('old-terminal-chat', 'u-runs', $1, 'old terminal run', now(), now(), now())`, storetest.SeedProjectID)
				require.NoError(t, err)
				ended := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
				const workflowID = "old-terminal-run"
				require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, &core.Workflow{
					ID: workflowID, ChatID: "old-terminal-chat", Thread: workflowID,
					WorkflowName: "builtin://agent", Status: status,
					CreatedAt: ended.Add(-time.Hour), CompletedAt: &ended,
				}))

				// Thousands of closed executions must not consume per-run
				// termination/describe calls or hide the one open execution.
				_, err = env.SQL.ExecContext(ctx, `INSERT INTO workflows
					(id, chat_id, thread, workflow_name, state, stop_reason, created_at, completed_at)
					SELECT 'closed-' || n, 'old-terminal-chat', 'closed-' || n,
					'builtin://agent', $2, $3, $1::timestamptz, $1::timestamptz
					FROM generate_series(1, 5000) AS n`, ended, core.WorkflowStateStopped, core.StopReasonCompleted)
				require.NoError(t, err)

				temporal := &terminalRowTemporal{open: true, keepOpen: keepOpen}
				checkClosed := func() {
					assert.False(t, temporal.open, "execution must close before either deletion")
					assert.Contains(t, temporal.terminated, workflowID)
					assert.Contains(t, temporal.described, workflowID)
				}
				cp := &terminalRowPlatform{beforeDelete: checkClosed}
				purger := &scriptedPurger{cancel: checkClosed}
				workflows := store.NewWorkflowExtStore(env.ORM)
				svc := NewTestAccount(t, WithAccountDeps(Deps{
					Logger: testkit.Logger(t), Config: config.Defaults(),
					Purger: purger, ControlPlane: cp, OpenRuns: workflows,
					// Terminal rows need only loading and Temporal closure; no
					// live-status mutation, pause or recovery collaborator is used.
					Runs: runs.New(runs.Deps{
						Workflows: workflows, Temporal: temporal,
						Repo: nil, Locks: nil, Chats: nil, Resolver: nil,
						Questions: nil, Pause: nil, Waits: nil,
					}),
				}))

				_, err = svc.DeleteAccount(accountAuthedCtx("u-runs", "owner@example.com"), deleteReq("owner@example.com"))

				assert.Equal(t, []string{workflowID}, temporal.terminated)
				assert.Equal(t, []string{workflowID}, temporal.described)
				assert.Positive(t, temporal.listed)
				assert.LessOrEqual(t, temporal.listed, 4*51)
				if keepOpen {
					require.ErrorContains(t, err, "nothing was deleted")
					assert.Zero(t, cp.calls)
					assert.Empty(t, purger.calls)
					assert.True(t, temporal.open)
				} else {
					require.NoError(t, err)
					assert.Equal(t, 1, cp.calls)
					assert.Len(t, purger.calls, 1)
					assert.False(t, temporal.open)
				}
			})
		}
	}
}
