package triggers

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/daemonplacement"

	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enums "go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

type capacityResolver struct{ wf *reliantv1.Workflow }

func (r capacityResolver) ResolveRunWorkflow(context.Context, string, string, string) (*reliantv1.Workflow, error) {
	return r.wf, nil
}

type describedStarter struct {
	*flakyStarter
	mu               sync.Mutex
	descriptions     map[string]*workflowservice.DescribeWorkflowExecutionResponse
	failDescriptions bool
}

func (s *describedStarter) ExecuteWorkflow(ctx context.Context, o client.StartWorkflowOptions, w interface{}, args ...interface{}) (client.WorkflowRun, error) {
	run, err := s.flakyStarter.ExecuteWorkflow(ctx, o, w, args...)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.descriptions[o.ID]; !ok {
		memo, err := converter.GetDefaultDataConverter().ToPayload(o.Memo["trigger_event_id"])
		if err != nil {
			return nil, err
		}
		s.descriptions[o.ID] = &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Execution: &commonpb.WorkflowExecution{WorkflowId: o.ID, RunId: run.GetRunID()}, FirstRunId: run.GetRunID(), Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING, Memo: &commonpb.Memo{Fields: map[string]*commonpb.Payload{"trigger_event_id": memo}}}}
	}
	return run, nil
}
func (s *describedStarter) DescribeWorkflowExecution(_ context.Context, id, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failDescriptions {
		return nil, errors.New("description reply lost")
	}
	return s.descriptions[id], nil
}

// Exercises the real Firer, Launcher transaction and PostgreSQL FIFO; only the
// external Temporal transport is deterministic. No chat status releases a slot.
func TestCapacityFirerLaunchFIFOAndTemporalRelease(t *testing.T) {
	f := newFireFixture(t, nil)
	ctx := context.Background()
	starter := &describedStarter{flakyStarter: f.starter, descriptions: map[string]*workflowservice.DescribeWorkflowExecutionResponse{}}
	launcher := launch.New(launch.Deps{Store: catalogpintest.Repo(t, f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Messages: messagewrite.Over(f.repo), Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Worktrees: store.NewWorktreeExtStore(f.repo.ORM()), Installs: daemonplacement.NewRecords(f.repo.ORM()), ProjectRows: store.NewProjectExtStore(f.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(f.repo.ORM()), Projects: projectaccess.NewFromORM(f.repo.ORM()), Selections: store.NewChatSelectionExtStore(f.repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(f.repo), Messages: store.NewMessageExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM())}), Temporal: starter, Runs: noopRunRecorder{}, TaskQueue: "test-queue"})
	resolver := capacityResolver{wf: &reliantv1.Workflow{Concurrency: &reliantv1.WorkflowConcurrency{MaxRunning: 1}}}
	f.firer = NewFirer(NewStores(f.repo), launcher).WithWorkflows(resolver).WithCapacityDescriptions(starter)
	starter.failDescriptions = true
	_, err := f.firer.Fire(ctx, f.fireAt(2))
	require.Error(t, err, "accepted Temporal start with lost description/binding must not release capacity")
	starter.failDescriptions = false
	first, err := f.firer.Fire(ctx, f.fireAt(2))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), first.Outcome)
	second, err := f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), second.Outcome)
	third, err := f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), third.Outcome)
	// A best-effort UI terminal stamp does not free a still-running Temporal chain.
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET run_status = 'completed' WHERE id = ?`, first.EventID).Exec(ctx)
	require.NoError(t, err)
	second, err = f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), second.Outcome)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET capacity_start_attempt_at=now()-interval '1 hour' WHERE id=?`, first.EventID).Exec(ctx)
	require.NoError(t, err)
	starter.mu.Lock()
	starter.descriptions[first.ChatID].WorkflowExecutionInfo.Status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	starter.mu.Unlock()
	// A later event cannot jump the older queued event even after capacity frees.
	third, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), third.Outcome)
	second, err = f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), second.Outcome)
	third, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), third.Outcome)
	// Removing the declaration's cap definitively settles a queued intent,
	// rather than leaving a poisoned FIFO head retrying forever.
	resolver.wf.Concurrency = nil
	third, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventSkipped), third.Outcome)
	// No waiting work is needed to persist terminal evidence: periodic
	// redrive scans occupied slots independently of delivery recovery.
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET capacity_start_attempt_at=now()-interval '1 hour' WHERE id=?`, second.EventID).Exec(ctx)
	require.NoError(t, err)
	starter.mu.Lock()
	starter.descriptions[second.ChatID].WorkflowExecutionInfo.Status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	starter.mu.Unlock()
	require.NoError(t, NewRedriver(NewStores(f.repo), starter, "test-queue").RedriveOnce(ctx))
	occupied, err := NewCapacityStores(f.repo.ORM()).ListTriggerCapacityExecutions(ctx, store.TriggerCapacityScope{UserID: f.trigger.UserID, ProjectID: f.trigger.ProjectID, WorkflowRef: workflowref.RefKey(f.trigger.Workflow)})
	require.NoError(t, err)
	require.Empty(t, occupied)
}
