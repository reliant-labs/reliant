// yours: scaffolded once, never touched again — forge will not overwrite this file
// Contract test rows; canonical pattern in `forge skill load testing/patterns`.
package workflowwrite_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/workflowwrite"
)

// fixture is the service over mocks whose transaction runs its body inline.
type fixture struct {
	svc       workflowwrite.Service
	tx        *workflowwrite.MockTx
	workflows *workflowwrite.MockWorkflows
	activity  *workflowwrite.MockActivity
	statuses  *workflowwrite.MockStatuses
	mailboxes *workflowwrite.MockMailboxes
	refetch   *workflowwrite.MockRefetch
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		tx: &workflowwrite.MockTx{RunTxFunc: func(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
			return fn(ctx)
		}},
		workflows: &workflowwrite.MockWorkflows{},
		activity:  &workflowwrite.MockActivity{EmitChatActivityIfChangedFunc: func(context.Context, string) error { return nil }},
		statuses:  &workflowwrite.MockStatuses{},
		mailboxes: &workflowwrite.MockMailboxes{},
		refetch:   &workflowwrite.MockRefetch{EmitChatRefetchFunc: func(context.Context, string, core.RefetchType) error { return nil }},
	}
	svc, err := workflowwrite.New(workflowwrite.Deps{
		Tx: f.tx, Workflows: f.workflows, Activity: f.activity,
		Statuses: f.statuses, Mailboxes: f.mailboxes, Refetch: f.refetch,
	})
	require.NoError(t, err)
	f.svc = svc
	return f
}

// A created workflow announces its chat's activity inside the write's
// transaction (so the announcement follows the commit); one with no chat
// announces nothing, and a nil row is refused before any transaction.
func TestCreateWorkflowAnnouncesItsChat(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.workflows.InsertWorkflowIfAbsentFunc = func(context.Context, *core.Workflow) error { return nil }

	require.NoError(t, f.svc.CreateWorkflow(context.Background(), &core.Workflow{ID: "w1", ChatID: "c1"}))
	require.Len(t, f.workflows.InsertWorkflowIfAbsentCalls(), 1)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
	require.Equal(t, "c1", f.activity.EmitChatActivityIfChangedCalls()[0].ChatID)

	require.NoError(t, f.svc.CreateWorkflow(context.Background(), &core.Workflow{ID: "w2"}))
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1, "a workflow with no chat announces nothing")

	require.EqualError(t, f.svc.CreateWorkflow(context.Background(), nil), "workflow cannot be nil")
	require.Len(t, f.tx.RunTxCalls(), 2)
}

// A failed start that was abandoned announces its chat; one that was not
// stranded (any more) announces nothing.
func TestAbandonFailedWorkflowStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	abandoned := true
	f.workflows.AbandonFailedWorkflowStartFunc = func(context.Context, string) (bool, error) { return abandoned, nil }
	f.workflows.LoadWorkflowFunc = func(_ context.Context, id string) (*core.Workflow, error) {
		return &core.Workflow{ID: id, ChatID: "c1"}, nil
	}

	ok, err := f.svc.AbandonFailedWorkflowStart(context.Background(), "w1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)

	abandoned = false
	ok, err = f.svc.AbandonFailedWorkflowStart(context.Background(), "w1")
	require.NoError(t, err)
	require.False(t, ok)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
}

// A status swap that moved the row announces its chat, on the status write's
// READ COMMITTED transaction; a lost swap, or a row with no chat, announces
// nothing.
func TestCompareAndSwapWorkflowStatusAnnouncesTheChat(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	won := true
	f.workflows.CompareAndSwapWorkflowStatusFunc = func(context.Context, string, core.WorkflowStatus, core.WorkflowStatus) (bool, error) {
		return won, nil
	}
	chatID := "c1"
	f.workflows.LoadWorkflowFunc = func(_ context.Context, id string) (*core.Workflow, error) {
		return &core.Workflow{ID: id, ChatID: chatID}, nil
	}

	ok, err := f.svc.CompareAndSwapWorkflowStatus(context.Background(), "w1", core.Active(), core.Pending())
	require.NoError(t, err)
	require.True(t, ok)
	cas := f.workflows.CompareAndSwapWorkflowStatusCalls()
	require.Len(t, cas, 1)
	require.Equal(t, core.Active(), cas[0].NewStatus)
	require.Equal(t, core.Pending(), cas[0].Expected)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
	require.Equal(t, "c1", f.activity.EmitChatActivityIfChangedCalls()[0].ChatID)
	dbtest.RequireTxPolicy(t, f.tx.RunTxCalls()[0].Policy, orm.ReadCommitted, orm.DefaultTxMaxAttempts, false)

	won = false
	ok, err = f.svc.CompareAndSwapWorkflowStatus(context.Background(), "w1", core.Active(), core.Pending())
	require.NoError(t, err)
	require.False(t, ok)
	require.Len(t, f.workflows.LoadWorkflowCalls(), 1, "a lost swap reads nothing")
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)

	won, chatID = true, ""
	ok, err = f.svc.CompareAndSwapWorkflowStatus(context.Background(), "w2", core.Active(), core.Pending())
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1, "a workflow with no chat announces nothing")
}

// Pausing and resuming a chat announce its activity; a failed write does not.
func TestPauseAndResumeAnnounceTheChat(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.workflows.PauseRunningWorkflowsByChatFunc = func(context.Context, string) error { return nil }
	f.workflows.ResumeWorkflowsByChatFunc = func(context.Context, string) error { return errors.New("boom") }

	require.NoError(t, f.svc.PauseRunningWorkflowsByChat(context.Background(), "c1"))
	require.EqualError(t, f.svc.ResumeWorkflowsByChat(context.Background(), "c1"), "boom")
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
	dbtest.RequireTxPolicy(t, f.tx.RunTxCalls()[0].Policy, orm.Serializable, orm.DefaultTxMaxAttempts, false)
}

// A stopped spawn moves from active (or, failing that, paused) to cancelled,
// cascades to its descendants and its threads, and resolves its queued mail
// in the same transaction, telling the chat's clients when any was resolved.
func TestCancelStoppedSpawn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.workflows.CompareAndSwapWorkflowStatusFunc = func(_ context.Context, _ string, _, expected core.WorkflowStatus) (bool, error) {
		return expected == core.Paused(), nil
	}
	f.statuses.CascadeTerminalStatusToDescendantsFunc = func(context.Context, string, core.WorkflowStopReason) error { return nil }
	f.statuses.CascadeTerminalStatusToThreadSubtreeFunc = func(context.Context, string, core.WorkflowStopReason) error { return nil }
	f.mailboxes.MarkQueuedAgentMessagesUndeliveredForWorkflowSubtreeFunc = func(context.Context, string) (int64, error) { return 2, nil }
	f.workflows.LoadWorkflowFunc = func(_ context.Context, id string) (*core.Workflow, error) {
		return &core.Workflow{ID: id, ChatID: "c1"}, nil
	}

	swapped, err := f.svc.CancelStoppedSpawn(context.Background(), "spawn")
	require.NoError(t, err)
	require.True(t, swapped)
	cas := f.workflows.CompareAndSwapWorkflowStatusCalls()
	require.Len(t, cas, 2)
	require.Equal(t, core.Active(), cas[0].Expected)
	require.Equal(t, core.Paused(), cas[1].Expected)
	require.Equal(t, core.Cancelled(), cas[1].NewStatus)
	require.Equal(t, core.StopReasonCancelled, f.statuses.CascadeTerminalStatusToDescendantsCalls()[0].Reason)
	require.Equal(t, core.StopReasonCancelled, f.statuses.CascadeTerminalStatusToThreadSubtreeCalls()[0].Reason)
	require.Len(t, f.refetch.EmitChatRefetchCalls(), 1)
	require.Equal(t, core.RefetchAgentMailbox, f.refetch.EmitChatRefetchCalls()[0].RefetchType)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1, "the swap announces the chat")
	require.Len(t, f.tx.RunTxCalls(), 1, "the stop is one commit")
}

// A cancelled run's unread mail is resolved for its own thread, and the chat's
// clients are told only when a row moved.
func TestResolveUnreadMail(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	resolved, failure := int64(0), error(nil)
	f.mailboxes.MarkQueuedAgentMessagesUndeliveredForThreadFunc = func(context.Context, string) (int64, error) { return resolved, failure }

	require.NoError(t, f.svc.ResolveUnreadMail(context.Background(), "c1", "th"))
	require.Equal(t, "th", f.mailboxes.MarkQueuedAgentMessagesUndeliveredForThreadCalls()[0].ToThreadID)
	require.Empty(t, f.refetch.EmitChatRefetchCalls(), "nothing moved")

	resolved = 1
	require.NoError(t, f.svc.ResolveUnreadMail(context.Background(), "c1", "th"))
	require.Len(t, f.refetch.EmitChatRefetchCalls(), 1)
	require.Equal(t, "c1", f.refetch.EmitChatRefetchCalls()[0].ChatID)
	require.Equal(t, core.RefetchAgentMailbox, f.refetch.EmitChatRefetchCalls()[0].RefetchType)

	failure = errors.New("db down")
	require.ErrorIs(t, f.svc.ResolveUnreadMail(context.Background(), "c1", "th"), failure)
}

// A spawn that already settled is left as it ended: nothing cascades.
func TestCancelStoppedSpawnLeavesASettledSpawn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.workflows.CompareAndSwapWorkflowStatusFunc = func(context.Context, string, core.WorkflowStatus, core.WorkflowStatus) (bool, error) {
		return false, nil
	}

	swapped, err := f.svc.CancelStoppedSpawn(context.Background(), "spawn")
	require.NoError(t, err)
	require.False(t, swapped)
	require.Empty(t, f.statuses.CascadeTerminalStatusToDescendantsCalls())
	require.Empty(t, f.mailboxes.MarkQueuedAgentMessagesUndeliveredForWorkflowSubtreeCalls())

	_, err = f.svc.CancelStoppedSpawn(context.Background(), "")
	require.EqualError(t, err, "workflow ID cannot be empty")
}
