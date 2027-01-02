// yours: scaffolded once, never touched again — forge will not overwrite this file
// Contract test rows; canonical pattern in `forge skill load testing/patterns`.
package statuswrite_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/statuswrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// fixture is the service over mocks whose transaction runs its body inline.
type fixture struct {
	svc       statuswrite.Service
	tx        *statuswrite.MockTx
	workflows *statuswrite.MockWorkflows
	threads   *statuswrite.MockThreads
	questions *statuswrite.MockQuestions
	activity  *statuswrite.MockActivity
	updates   *statuswrite.MockUpdates
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		tx: &statuswrite.MockTx{RunTxFunc: func(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
			return fn(ctx)
		}},
		workflows: &statuswrite.MockWorkflows{},
		threads:   &statuswrite.MockThreads{},
		questions: &statuswrite.MockQuestions{},
		activity:  &statuswrite.MockActivity{EmitChatActivityIfChangedFunc: func(context.Context, string) error { return nil }},
		updates:   &statuswrite.MockUpdates{EmitQuestionUpdateFunc: func(context.Context, string, core.QuestionUpdate) error { return nil }},
	}
	svc, err := statuswrite.New(statuswrite.Deps{
		Tx: f.tx, Workflows: f.workflows, Threads: f.threads,
		Questions: f.questions, Activity: f.activity, Updates: f.updates,
	})
	require.NoError(t, err)
	f.svc = svc
	return f
}

// A workflow status write announces its chat's activity inside the write's
// transaction (so the announcement follows the commit); one with no chat
// announces nothing.
func TestUpdateWorkflowStatusAnnouncesItsChat(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.workflows.UpdateWorkflowStatusFunc = func(context.Context, string, core.WorkflowStatus) error { return nil }
	f.workflows.LoadWorkflowFunc = func(_ context.Context, id string) (*core.Workflow, error) {
		if id == "w-nochat" {
			return &core.Workflow{ID: id}, nil
		}
		return &core.Workflow{ID: id, ChatID: "c1"}, nil
	}

	require.NoError(t, f.svc.UpdateWorkflowStatus(context.Background(), "w1", core.Active()))
	require.Len(t, f.tx.RunTxCalls(), 1)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
	require.Equal(t, "c1", f.activity.EmitChatActivityIfChangedCalls()[0].ChatID)

	require.NoError(t, f.svc.UpdateWorkflowStatus(context.Background(), "w-nochat", core.Active()))
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1, "a workflow with no chat announces nothing")
}

// EnsureWorkflowRunning writes only a workflow that is neither active nor
// paused.
func TestEnsureWorkflowRunningWritesOnlyAStoppedRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rows := map[string]*core.Workflow{
		"active":    {ID: "active", ChatID: "c1", Status: core.Active()},
		"paused":    {ID: "paused", ChatID: "c1", Status: core.Paused()},
		"completed": {ID: "completed", ChatID: "c1", Status: core.Completed()},
	}
	f.workflows.LoadWorkflowFunc = func(_ context.Context, id string) (*core.Workflow, error) { return rows[id], nil }
	f.workflows.CompareAndSwapWorkflowStatusFunc = func(_ context.Context, id string, _, expected core.WorkflowStatus) (bool, error) {
		return expected == rows[id].Status, nil
	}

	f.svc.EnsureWorkflowRunning(context.Background(), "", "c1")
	f.svc.EnsureWorkflowRunning(context.Background(), "active", "c1")
	f.svc.EnsureWorkflowRunning(context.Background(), "paused", "c1")
	f.svc.EnsureWorkflowRunning(context.Background(), "missing", "c1")
	require.Empty(t, f.workflows.CompareAndSwapWorkflowStatusCalls())

	f.svc.EnsureWorkflowRunning(context.Background(), "completed", "c1")
	swaps := f.workflows.CompareAndSwapWorkflowStatusCalls()
	require.Len(t, swaps, 1)
	require.Equal(t, "completed", swaps[0].ID)
	require.Equal(t, core.Active(), swaps[0].NewStatus)
	require.Equal(t, core.Completed(), swaps[0].Expected)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)

	// Paused or cancelled between the read and the write: that stays, and the
	// write is not tried again.
	for i, between := range []core.WorkflowStatus{core.Paused(), core.Cancelled()} {
		row := core.Pending()
		rows["moved"] = &core.Workflow{ID: "moved", ChatID: "c1", Status: row}
		f.workflows.CompareAndSwapWorkflowStatusFunc = func(_ context.Context, _ string, to, expected core.WorkflowStatus) (bool, error) {
			row = between
			if expected != row {
				return false, nil
			}
			row = to
			return true, nil
		}
		f.svc.EnsureWorkflowRunning(context.Background(), "moved", "c1")
		require.Equal(t, between, row)
		require.Len(t, f.workflows.CompareAndSwapWorkflowStatusCalls(), 2+i)
		require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
	}
	require.Empty(t, f.workflows.UpdateWorkflowStatusCalls())
}

// A thread that completed or was cancelled closes its pending questions and
// announces each on its chat's feed; a failed or running one closes none.
func TestUpdateThreadStatusClosesQuestionsOnlyOfAFinishedThread(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.threads.UpdateThreadStatusFunc = func(_ context.Context, id string, status core.ThreadStatus, _ *time.Time) (*core.Thread, error) {
		return &core.Thread{ID: id, Status: status}, nil
	}
	f.questions.ClosePendingQuestionsForThreadsFunc = func(_ context.Context, ids []string, _ *string) ([]store.ClosedQuestion, error) {
		return []store.ClosedQuestion{{ID: "q1", ChatID: "c1", ThreadID: ids[0]}}, nil
	}

	_, err := f.svc.UpdateThreadStatus(context.Background(), "t1", core.ThreadStatusFailed, nil)
	require.NoError(t, err)
	_, err = f.svc.UpdateThreadStatus(context.Background(), "t1", core.ThreadStatusRunning, nil)
	require.NoError(t, err)
	require.Empty(t, f.questions.ClosePendingQuestionsForThreadsCalls())

	_, err = f.svc.UpdateThreadStatus(context.Background(), "t1", core.ThreadStatusCompleted, nil)
	require.NoError(t, err)
	require.Len(t, f.questions.ClosePendingQuestionsForThreadsCalls(), 1)
	require.Equal(t, []string{"t1"}, f.questions.ClosePendingQuestionsForThreadsCalls()[0].ThreadIDs)
	require.Len(t, f.updates.EmitQuestionUpdateCalls(), 1)
	require.Equal(t, "resolved", f.updates.EmitQuestionUpdateCalls()[0].Update.Status)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)

	_, err = f.svc.UpdateThreadStatus(context.Background(), "", core.ThreadStatusCompleted, nil)
	require.Error(t, err, "an empty thread id fails closed")
}

// A failed question close fails the status write, so a transaction around it
// rolls back.
func TestUpdateThreadStatusFailsWhenTheCloseFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.threads.UpdateThreadStatusFunc = func(_ context.Context, id string, status core.ThreadStatus, _ *time.Time) (*core.Thread, error) {
		return &core.Thread{ID: id, Status: status}, nil
	}
	f.questions.ClosePendingQuestionsForThreadsFunc = func(context.Context, []string, *string) ([]store.ClosedQuestion, error) {
		return nil, errors.New("boom")
	}
	_, err := f.svc.UpdateThreadStatus(context.Background(), "t1", core.ThreadStatusCancelled, nil)
	require.ErrorContains(t, err, "boom")
}

// The thread cascade ends the subtree at the reason's thread status and
// closes its questions; a pause is a no-op and a failure closes none.
func TestCascadeTerminalStatusToThreadSubtree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.threads.CascadeTerminalStatusToThreadSubtreeFunc = func(context.Context, string, core.ThreadStatus) error { return nil }
	f.questions.ClosePendingQuestionsInWorkflowSubtreeFunc = func(context.Context, string, *string) ([]store.ClosedQuestion, error) {
		return nil, nil
	}

	require.NoError(t, f.svc.CascadeTerminalStatusToThreadSubtree(context.Background(), "w1", core.StopReasonPaused))
	require.Empty(t, f.threads.CascadeTerminalStatusToThreadSubtreeCalls())

	require.NoError(t, f.svc.CascadeTerminalStatusToThreadSubtree(context.Background(), "w1", core.StopReasonFailed))
	require.Len(t, f.threads.CascadeTerminalStatusToThreadSubtreeCalls(), 1)
	require.Equal(t, core.ThreadStatusFailed, f.threads.CascadeTerminalStatusToThreadSubtreeCalls()[0].Status)
	require.Empty(t, f.questions.ClosePendingQuestionsInWorkflowSubtreeCalls())

	require.NoError(t, f.svc.CascadeTerminalStatusToThreadSubtree(context.Background(), "w1", core.StopReasonCancelled))
	require.Len(t, f.questions.ClosePendingQuestionsInWorkflowSubtreeCalls(), 1)
	require.Equal(t, "w1", f.questions.ClosePendingQuestionsInWorkflowSubtreeCalls()[0].WorkflowID)

	require.Error(t, f.svc.CascadeTerminalStatusToThreadSubtree(context.Background(), "", core.StopReasonCancelled))
}

// The reaper closes the questions of only the reaped threads that finished.
func TestReapOrphanedThreadsClosesQuestionsOfFinishedThreads(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.threads.ReapOrphanedThreadsFunc = func(context.Context) ([]core.ReapedThread, error) {
		return []core.ReapedThread{
			{ThreadID: "done", Status: core.ThreadStatusCompleted},
			{ThreadID: "failed", Status: core.ThreadStatusFailed},
			{ThreadID: "stopped", Status: core.ThreadStatusCancelled},
		}, nil
	}
	f.questions.ClosePendingQuestionsForThreadsFunc = func(context.Context, []string, *string) ([]store.ClosedQuestion, error) {
		return nil, nil
	}

	reaped, err := f.svc.ReapOrphanedThreads(context.Background())
	require.NoError(t, err)
	require.Len(t, reaped, 3)
	require.Len(t, f.questions.ClosePendingQuestionsForThreadsCalls(), 1)
	require.Equal(t, []string{"done", "stopped"}, f.questions.ClosePendingQuestionsForThreadsCalls()[0].ThreadIDs)
}

// The revivals fail closed on an empty id before reaching the store.
func TestRevivalsRefuseAnEmptyID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.svc.ReviveThread(context.Background(), "")
	require.Error(t, err)
	_, _, err = f.svc.ReviveSubtreeLiveAt(context.Background(), "", time.Now())
	require.Error(t, err)
	require.Empty(t, f.threads.ReviveThreadCalls())
	require.Empty(t, f.workflows.ReviveSubtreeLiveAtCalls())
}
