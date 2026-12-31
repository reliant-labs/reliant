// Copyright (c) 2026 Reliant Labs
package account

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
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
	client.Client
	mu         sync.Mutex
	open       map[string]bool
	keepOpen   bool
	fail       map[string]bool
	terminated []string
	described  []string
	listed     int
}

func (c *terminalRowTemporal) ListWorkflow(_ context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listed++
	response := &workflowservice.ListWorkflowExecutionsResponse{}
	// Even the restarted execution is permanently absent from visibility.
	return response, nil
}

func (c *terminalRowTemporal) TerminateWorkflow(_ context.Context, id, _ string, _ string, _ ...interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.terminated = append(c.terminated, id)
	if c.fail[id] {
		return errors.New("interrupted attempt")
	}
	if !c.keepOpen {
		c.open[id] = false
	}
	return nil
}

func (c *terminalRowTemporal) DescribeWorkflowExecution(_ context.Context, id, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.described = append(c.described, id)
	status := enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED
	if c.open[id] {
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

func (c *terminalRowTemporal) ExecuteWorkflow(_ context.Context, opts client.StartWorkflowOptions, _ interface{}, _ ...interface{}) (client.WorkflowRun, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open[opts.ID] = true
	return nil, nil
}

func TestDeletionClosureProgressAndRecovery(t *testing.T) {
	for _, refusal := range []bool{false, true} {
		t.Run(map[bool]string{false: "end-runs-failure", true: "platform-refusal"}[refusal], func(t *testing.T) {
			env := storetest.New(t)
			ctx := t.Context()
			_, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, user_id, project_id, title) VALUES ('recovery-chat', 'u-runs', $1, 'recovery')`, storetest.SeedProjectID)
			require.NoError(t, err)
			for _, id := range []string{"first", "second"} {
				require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, &core.Workflow{ID: id, ChatID: "recovery-chat", Thread: id, WorkflowName: "builtin://agent", Status: core.Completed(), CreatedAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)}))
			}
			fake := &terminalRowTemporal{open: map[string]bool{}, fail: map[string]bool{"second": !refusal}}
			decorated := rtemporal.WithDeleteClosures(fake, env.ORM)
			workflows := store.NewWorkflowExtStore(env.ORM)
			cp := &stubControlPlane{}
			if refusal {
				cp.blockers = []controlplane.AccountDeletionBlocker{{Detail: "refused"}}
				cp.lateBlockers = true
			}
			svc := NewTestAccount(t, WithAccountDeps(Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Purger: &scriptedPurger{}, ControlPlane: cp, OpenRuns: workflows,
				Runs: runs.New(runs.Deps{Workflows: workflows, Temporal: decorated}),
			}))
			_, err = svc.DeleteAccount(accountAuthedCtx("u-runs", "owner@example.com"), deleteReq("owner@example.com"))
			require.Error(t, err)
			remaining, err := workflows.ListOpenAccountRuns(ctx, "u-runs")
			require.NoError(t, err)
			if refusal {
				require.Empty(t, remaining)
			} else {
				require.Equal(t, []core.OpenRun{{ChatID: "recovery-chat", WorkflowID: "second"}}, remaining)
				// A deterministic interrupted attempt leaves first verified; retry only
				// checks second, without rediscovering or spending time on first.
				fake.fail["second"] = false
				require.NoError(t, svc.endRuns(ctx, "u-runs", time.Second))
				require.Equal(t, []string{"first", "second", "second"}, sortedIDs(fake.terminated))
			}
			_, err = decorated.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "first"}, "agent")
			require.NoError(t, err)
			remaining, err = workflows.ListOpenAccountRuns(ctx, "u-runs")
			require.NoError(t, err)
			require.Equal(t, []core.OpenRun{{ChatID: "recovery-chat", WorkflowID: "first"}}, remaining, "restart must atomically invalidate verification")
		})
	}
}

func sortedIDs(ids []string) []string {
	result := append([]string(nil), ids...)
	sort.Strings(result)
	return result
}

// Exercise the real account selection and TerminateForDelete together: an old
// terminal row must not let deletion bypass a still-open Temporal execution.
func TestDeleteAccount_OldTerminalRowsRequireExecutionClosure(t *testing.T) {
	testkit.Slow(t, "checks 5,001 historical executions against Postgres per scenario")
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

				// Every unverified historical row requires authoritative checking.
				_, err = env.SQL.ExecContext(ctx, `INSERT INTO workflows
					(id, chat_id, thread, workflow_name, state, stop_reason, created_at, completed_at)
					SELECT 'closed-' || n, 'old-terminal-chat', 'closed-' || n,
					'builtin://agent', $2, $3, $1::timestamptz, $1::timestamptz
					FROM generate_series(1, 5000) AS n`, ended, core.WorkflowStateStopped, core.StopReasonCompleted)
				require.NoError(t, err)

				temporal := &terminalRowTemporal{open: map[string]bool{workflowID: true}, keepOpen: keepOpen}
				checkClosed := func() {
					assert.False(t, temporal.open[workflowID], "execution must close before either deletion")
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
						Workflows: workflows, Temporal: rtemporal.WithDeleteClosures(temporal, env.ORM),
						Repo: nil, Locks: nil, Chats: nil, Resolver: nil,
						Questions: nil, Pause: nil, Waits: nil,
					}),
				}))

				_, err = svc.DeleteAccount(accountAuthedCtx("u-runs", "owner@example.com"), deleteReq("owner@example.com"))

				assert.Len(t, temporal.terminated, 5001)
				assert.Len(t, temporal.described, 10002)
				assert.Zero(t, temporal.listed)
				var verified int
				require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM workflow_delete_closures WHERE verified`).Scan(&verified))
				if keepOpen {
					assert.Equal(t, 5000, verified)
				} else {
					assert.Equal(t, 5001, verified)
				}
				if keepOpen {
					require.ErrorContains(t, err, "nothing was deleted")
					assert.Zero(t, cp.calls)
					assert.Empty(t, purger.calls)
					assert.True(t, temporal.open[workflowID])
				} else {
					require.NoError(t, err)
					assert.Equal(t, 1, cp.calls)
					assert.Len(t, purger.calls, 1)
					assert.False(t, temporal.open[workflowID])
				}
			})
		}
	}
}
