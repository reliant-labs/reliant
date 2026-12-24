package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

func TestRecordAttentionDurableFailureAndIdentity(t *testing.T) {
	wantErr := errors.New("attention storage unavailable")
	calls := 0
	store := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "actual", LaunchKind: string(core.TriggerEventKindSchedule)}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
	attention := &MockAttentionRecorder{
		ApplyAttentionUpdateFunc: func(_ context.Context, u core.AttentionUpdate) (core.AttentionResult, error) {
			calls++
			require.Equal(t, "actual", u.ChatID)
			require.Equal(t, "finish", u.Phase)
			return core.AttentionResult{}, wantErr
		},
	}
	a := NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: store, Triggers: &MockStatusTriggers{}, Attention: attention})
	in := WorkflowStatusInput{ChatID: "actual", Status: "failed", LaunchRun: true, Attention: &core.AttentionUpdate{ChatID: "forged", Phase: "start"}}
	_, err := a.recordAttention(context.Background(), in)
	require.ErrorIs(t, err, wantErr)
	require.Equal(t, 1, calls)
	in.LaunchRun = false
	result, err := a.recordAttention(context.Background(), in)
	require.NoError(t, err)
	require.False(t, result.Managed)
	require.Equal(t, 1, calls)
	in.ParentWorkflowID = "parent"
	_, err = a.recordAttention(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
}

// The owner's clients are told to read their Inbox when an update moved the
// incident they see there, and only then.
func TestRecordAttentionTellsTheInboxWhenTheIncidentMoved(t *testing.T) {
	t.Parallel()
	store := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "chat", UserID: "owner", LaunchKind: string(core.TriggerEventKindSchedule)}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
	for _, moved := range []bool{true, false} {
		attention := &MockAttentionRecorder{ApplyAttentionUpdateFunc: func(context.Context, core.AttentionUpdate) (core.AttentionResult, error) {
			return core.AttentionResult{Managed: true, Moved: moved}, nil
		}}
		inbox := &MockUserRefetcher{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error {
			return errors.New("not delivered")
		}}
		a := NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: store, Triggers: &MockStatusTriggers{}, Attention: attention, Inbox: inbox})
		result, err := a.recordAttention(context.Background(), WorkflowStatusInput{ChatID: "chat", Status: "failed", LaunchRun: true, Attention: &core.AttentionUpdate{}})
		require.NoError(t, err, "the incident stands when its event is lost")
		require.True(t, result.Managed)
		calls := inbox.Calls("EmitUserRefetch")
		if !moved {
			require.Empty(t, calls)
			continue
		}
		require.Len(t, calls, 1)
		require.Equal(t, "owner", calls[0].Args[1])
		require.Equal(t, core.RefetchInbox, calls[0].Args[2])
	}
}

type unavailableReceiptStore struct{ RunRecords }

func (s unavailableReceiptStore) SetLaunchEventRunStatus(context.Context, string, string) error {
	return errors.New("receipt unavailable")
}

func TestAttentionReceiptFailureRollsBackCompletedLifecycle(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t, false)
	ctx := context.Background()
	chatID := f.launch(core.TriggerEventKindSchedule, db.Active())
	in := WorkflowStatusInput{ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Status: "completed", Outcome: "failure", LaunchRun: true, Thread: chatID,
		Attention: &core.AttentionUpdate{RunID: uuid.NewString(), StartedAt: time.Now().UTC(), Key: "incident", Phase: "finish", State: "action_required"}}
	var out WorkflowStatusOutput
	err := f.h.ExecuteActivity(NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: catalogpintest.Repo(t, f.h.Repo()), Triggers: NewTriggerReads(f.h.Repo().ORM()), Runs: unavailableReceiptStore{NewRunRecords(f.h.Repo().ORM())}}).Execute, in, &out)
	require.Error(t, err)
	wf, err := store.LoadWorkflow(ctx, f.h.Repo().ORM(), chatID)
	require.NoError(t, err)
	require.Equal(t, db.Active(), wf.Status, "cannot commit a completed lifecycle without its semantic fallback receipt")
	managed, err := store.AttentionManagedChats(ctx, f.h.Repo().ORM(), f.userID, []string{chatID})
	require.NoError(t, err)
	require.False(t, managed[chatID])
}

type unavailableAttentionStore struct{}

func (s unavailableAttentionStore) ApplyAttentionUpdate(context.Context, core.AttentionUpdate) (core.AttentionResult, error) {
	return core.AttentionResult{}, errors.New("attention storage unavailable")
}

func TestAttentionSuccessfulEscalationPersistsAtomically(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "committed", true: "lost-write"}[lost], func(t *testing.T) {
			f := newStreakFixture(t, false)
			ctx := context.Background()
			chatID := f.launch(core.TriggerEventKindSchedule, db.Active())
			in := WorkflowStatusInput{ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Status: "completed", Outcome: "success", LaunchRun: true, Thread: chatID,
				Attention: &core.AttentionUpdate{RunID: uuid.NewString(), StartedAt: time.Now().UTC(), Key: "incident", Phase: "finish", State: "action_required"}}
			deps := workflowStatusDeps(catalogpintest.Repo(t, f.h.Repo()))
			if lost {
				deps.Attention = unavailableAttentionStore{}
			}
			var out WorkflowStatusOutput
			err := f.h.ExecuteActivity(NewWorkflowStatusActivity(deps).Execute, in, &out)
			wf, getErr := store.LoadWorkflow(ctx, f.h.Repo().ORM(), chatID)
			require.NoError(t, getErr)
			incidents, listErr := store.ListAttentionIncidents(ctx, f.h.Repo().ORM(), f.userID)
			require.NoError(t, listErr)
			if lost {
				require.Error(t, err)
				require.Equal(t, db.Active(), wf.Status)
				require.Empty(t, incidents)
				return
			}
			require.NoError(t, err)
			require.Equal(t, db.Completed(), wf.Status)
			require.Len(t, incidents, 1)
			require.Equal(t, "action_required", incidents[0].State)
		})
	}
}

func TestAttentionTerminalPersistenceLossKeepsLegacyFailureVisible(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t, false)
	ctx := context.Background()
	chatID := f.launch(core.TriggerEventKindSchedule, db.Active())
	at := time.Now().UTC().Add(-time.Minute)
	actorID := uuid.NewString()
	_, err := NewAttentionRecorder(f.h.Repo().ORM()).ApplyAttentionUpdate(ctx, core.AttentionUpdate{ChatID: chatID, RunID: actorID, StartedAt: at, Phase: "start", Key: "observer"})
	require.NoError(t, err)
	in := WorkflowStatusInput{ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Status: "completed", Outcome: "failure", LaunchRun: true, Thread: chatID,
		Attention: &core.AttentionUpdate{RunID: actorID, StartedAt: at, Key: "observer", Phase: "finish", State: "action_required", FailureClass: "unsuccessful"}}
	var out WorkflowStatusOutput
	err = f.h.ExecuteActivity(NewWorkflowStatusActivity(func() WorkflowStatusDeps {
		d := workflowStatusDeps(catalogpintest.Repo(t, f.h.Repo()))
		d.Attention = unavailableAttentionStore{}
		return d
	}()).Execute, in, &out)
	require.Error(t, err, "terminal activity retries rather than acknowledge a lost transition")
	managed, err := store.AttentionManagedChats(ctx, f.h.Repo().ORM(), f.userID, []string{chatID})
	require.NoError(t, err)
	require.False(t, managed[chatID], "a bare observer registration cannot permanently suppress failure")
	wf, err := store.LoadWorkflow(ctx, f.h.Repo().ORM(), chatID)
	require.NoError(t, err)
	require.Equal(t, db.Active(), wf.Status, "attention failure rolls back the false completed lifecycle")
	// The runtime turns exhausted terminal persistence into a true Temporal
	// failure; the existing active-row reconciler then restores failed state.
	require.NoError(t, rowreads.StatusesOf(f.h.Repo()).UpdateWorkflowStatus(ctx, chatID, db.Failed()))
	firings, err := store.FiringsSinceLastUnmanagedSuccess(ctx, f.h.Repo().ORM(), f.userID, []string{f.triggerID}, 20)
	require.NoError(t, err)
	require.NotEmpty(t, firings[f.triggerID], "reconciled execution failure remains available to legacy inbox")
}

// Real status bookkeeping remains failed (including semantic failure routing),
// while a newer repair owner controls whether that incident pages its human.
func TestAttentionPreservesFailedOutcomeWhileRepairOwnsIncident(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t, false)
	ctx := context.Background()
	observer := f.launch(core.TriggerEventKindSchedule, db.Active())
	repair := f.launch(core.TriggerEventKindWorkflowEvent, db.Active())
	at := time.Now().UTC().Add(-time.Minute)
	actorID := uuid.NewString()
	_, err := NewAttentionRecorder(f.h.Repo().ORM()).ApplyAttentionUpdate(ctx, core.AttentionUpdate{ChatID: observer, RunID: actorID, StartedAt: at, Phase: "start", Key: "repo:one:pr:12"})
	require.NoError(t, err)
	_, err = NewAttentionRecorder(f.h.Repo().ORM()).ApplyAttentionUpdate(ctx, core.AttentionUpdate{ChatID: repair, RunID: uuid.NewString(), StartedAt: at.Add(time.Second), Phase: "start", Key: "repo:one:pr:12", State: "recovering", RecoveryTimeout: time.Hour})
	require.NoError(t, err)
	// A late observer failure is fenced but remains an honest unsuccessful job.
	in := WorkflowStatusInput{ChatID: observer, WorkflowID: observer, WorkflowName: "builtin://agent", Status: "completed", Outcome: "failure", LaunchRun: true, Thread: observer,
		Attention: &core.AttentionUpdate{RunID: actorID, StartedAt: at, Key: "repo:one:pr:12", Phase: "finish", State: "action_required", FailureClass: "unsuccessful"}}
	var out WorkflowStatusOutput
	require.NoError(t, f.h.ExecuteActivity(NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, f.h.Repo()))).Execute, in, &out))
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), observer)
	require.NoError(t, err)
	require.False(t, chat.Unread)
	var status string
	require.NoError(t, f.h.DB().QueryRowContext(ctx, `SELECT run_status FROM trigger_events WHERE chat_id=$1`, observer).Scan(&status))
	require.Equal(t, core.TriggerRunFailed, status)
	incidents, err := store.ListAttentionIncidents(ctx, f.h.Repo().ORM(), f.userID)
	require.NoError(t, err)
	require.Len(t, incidents, 1)
	require.Equal(t, "recovering", incidents[0].State)
}
