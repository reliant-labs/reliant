// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// runHistory is a run's history so far; err fails reading it.
type runHistory struct {
	events []*historypb.HistoryEvent
	err    error
	reads  int
}

func (h *runHistory) GetWorkflowHistory(context.Context, string, string, bool, enums.HistoryEventFilterType) client.HistoryEventIterator {
	h.reads++
	return &historyEvents{left: h.events, err: h.err}
}

type historyEvents struct {
	left []*historypb.HistoryEvent
	err  error
}

func (i *historyEvents) HasNext() bool { return len(i.left) > 0 || i.err != nil }

func (i *historyEvents) Next() (*historypb.HistoryEvent, error) {
	if len(i.left) == 0 {
		return nil, i.err
	}
	next := i.left[0]
	i.left = i.left[1:]
	return next, nil
}

func signalled(name string) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionSignaledEventAttributes{
			WorkflowExecutionSignaledEventAttributes: &historypb.WorkflowExecutionSignaledEventAttributes{SignalName: name},
		},
	}
}

// stoppingRepo stops the run between the report's read of its row and its
// write, once.
type stoppingRepo struct {
	catalogpin.Repo
	stop db.WorkflowStatus
	done bool
}

func (r *stoppingRepo) CompareAndSwapWorkflowStatus(ctx context.Context, id string, next, expected db.WorkflowStatus) (bool, error) {
	if !r.done {
		r.done = true
		if err := r.Repo.UpdateWorkflowStatus(ctx, id, r.stop); err != nil {
			return false, err
		}
	}
	return r.Repo.CompareAndSwapWorkflowStatus(ctx, id, next, expected)
}

// A run reports its start over a row that says it was stopped. The stop stays
// when it is this run's own, and everything else the report writes is written
// all the same; how an earlier run on the row ended gives way.
func TestWorkflowStatus_StartedKeepsThisRunsStop(t *testing.T) {
	t.Parallel()
	pause, resume := signalled(workflow.SignalPause), signalled(workflow.SignalResume)
	cancel := &historypb.HistoryEvent{EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_CANCEL_REQUESTED}

	for name, tc := range map[string]struct {
		row     db.WorkflowStatus
		during  *db.WorkflowStatus // written between the report's read and its write
		history runHistory
		resumed bool
		want    db.WorkflowStatus
		thread  db.ThreadStatus
	}{
		"ordinary start":                  {row: db.Pending(), want: db.Active(), thread: db.ThreadStatusRunning},
		"paused first":                    {row: db.Paused(), history: runHistory{events: []*historypb.HistoryEvent{pause}}, want: db.Paused(), thread: db.ThreadStatusRunning},
		"paused and resumed":              {row: db.Paused(), history: runHistory{events: []*historypb.HistoryEvent{pause, resume}}, want: db.Active(), thread: db.ThreadStatusRunning},
		"paused during the report":        {row: db.Pending(), during: ptr.Of(db.Paused()), history: runHistory{events: []*historypb.HistoryEvent{pause}}, want: db.Paused(), thread: db.ThreadStatusRunning},
		"cancelled first":                 {row: db.Cancelled(), history: runHistory{events: []*historypb.HistoryEvent{cancel}}, want: db.Cancelled(), thread: db.ThreadStatusCancelled},
		"cancelled during the report":     {row: db.Pending(), during: ptr.Of(db.Cancelled()), history: runHistory{events: []*historypb.HistoryEvent{cancel}}, want: db.Cancelled(), thread: db.ThreadStatusCancelled},
		"new run over a paused row":       {row: db.Paused(), want: db.Active(), thread: db.ThreadStatusRunning},
		"new run over a cancelled row":    {row: db.Cancelled(), want: db.Active(), thread: db.ThreadStatusRunning},
		"new run over a failed row":       {row: db.Failed(), history: runHistory{events: []*historypb.HistoryEvent{pause}}, want: db.Active(), thread: db.ThreadStatusRunning},
		"history that cannot be read":     {row: db.Paused(), history: runHistory{err: errors.New("unreachable")}, want: db.Active(), thread: db.ThreadStatusRunning},
		"the report that answers a pause": {row: db.Paused(), history: runHistory{events: []*historypb.HistoryEvent{pause}}, resumed: true, want: db.Active(), thread: db.ThreadStatusRunning},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := NewIdempotencyTestHelper(t)
			defer h.Cleanup()
			ctx := context.Background()
			userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			h.CreateTestProject(ctx, projectID, userID)
			h.CreateTestChat(ctx, chatID, projectID, userID)
			repo := catalogpintest.Repo(t, h.Repo())
			require.NoError(t, repo.CreateWorkflow(ctx, &db.Workflow{ID: chatID, ChatID: chatID, WorkflowName: "builtin://chat", Thread: chatID, Status: tc.row}))
			if tc.thread == db.ThreadStatusCancelled {
				_, err := repo.UpdateThreadStatus(ctx, chatID, db.ThreadStatusCancelled, nil)
				require.NoError(t, err)
			}

			var status WorkflowStatusStore = repo
			if tc.during != nil {
				status = &stoppingRepo{Repo: repo, stop: *tc.during}
			}
			a := NewWorkflowStatusActivity(workflowStatusDeps(status))
			a.history = &tc.history
			source := &db.RunWorkflowSource{CatalogPin: "pin1", Root: db.RunRootDefinition{Ref: "chat", Source: "builtin", ClosureDigest: "wfc1:x"}}
			var out WorkflowStatusOutput
			require.NoError(t, h.ExecuteActivity(a.Execute, WorkflowStatusInput{
				ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://chat", Status: "started", Thread: chatID,
				Resumed: tc.resumed, WorkflowSource: source,
			}, &out))

			run, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, run.Status)
			if tc.row == db.Pending() && tc.during == nil {
				assert.Zero(t, tc.history.reads, "an ordinary start does not read its history")
			}

			// What else the report writes, whoever won.
			thread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
			require.NoError(t, err)
			assert.Equal(t, tc.thread, thread.Status)
			recorded, err := readRunSource(ctx, h.Repo(), chatID)
			require.NoError(t, err)
			require.NotNil(t, recorded)
			assert.Equal(t, "wfc1:x", recorded.Root.ClosureDigest)
			chat, err := store.GetChatRow(ctx, h.Repo().ORM(), chatID)
			require.NoError(t, err)
			if !tc.resumed {
				require.NotNil(t, chat.RunID)
				assert.Equal(t, "default-test-run-id", *chat.RunID)
			}
			var notices []string
			require.NoError(t, h.Repo().ORM().Bun().NewRaw(`SELECT data FROM chat_updates WHERE chat_id = ? AND update_type = ?`,
				chatID, db.UpdateTypeWorkflowStatus).Scan(ctx, &notices))
			require.Len(t, notices, 1)
			var notice struct {
				Status string `json:"status"`
			}
			require.NoError(t, json.Unmarshal([]byte(notices[0]), &notice))
			assert.Equal(t, "started", notice.Status)
		})
	}
}
