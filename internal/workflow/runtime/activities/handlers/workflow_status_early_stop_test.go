// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	sdkworkflow "go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// runHistory is a run's history so far. The first failing reads fail, and after
// runs when one is done.
type runHistory struct {
	events  []*historypb.HistoryEvent
	failing int
	after   func()
	reads   int
}

func (h *runHistory) GetWorkflowHistory(context.Context, string, string, bool, enums.HistoryEventFilterType) client.HistoryEventIterator {
	h.reads++
	if h.reads <= h.failing {
		return &historyEvents{err: errors.New("unreachable")}
	}
	events := &historyEvents{left: h.events}
	if h.after != nil {
		h.after()
	}
	return events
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

// startReport runs the start report of a run whose row reads paused, retried as
// the run retries it.
func startReport(t *testing.T, h *IdempotencyTestHelper, history *runHistory) (chatID string) {
	t.Helper()
	ctx := context.Background()
	userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	repo := catalogpintest.Repo(t, h.Repo())
	require.NoError(t, repo.CreateWorkflow(ctx, &db.Workflow{ID: chatID, ChatID: chatID, WorkflowName: "builtin://chat", Thread: chatID, Status: db.Paused()}))
	a := NewWorkflowStatusActivity(workflowStatusDeps(repo))
	a.history = history

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.Execute, activity.RegisterOptions{Name: "WorkflowStatus"})
	env.ExecuteWorkflow(func(ctx sdkworkflow.Context) error {
		ctx = sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{StartToCloseTimeout: time.Minute, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 3}})
		return sdkworkflow.ExecuteActivity(ctx, "WorkflowStatus", WorkflowStatusInput{
			ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://chat", Status: "started", Thread: chatID,
		}).Get(ctx, nil)
	})
	require.NoError(t, env.GetWorkflowError())
	return chatID
}

// A pause of the new run that arrives over the earlier run's, while the report
// reads the history, changes nothing in the row and still stays.
func TestWorkflowStatus_StartedKeepsAPauseOverAnEarlierOne(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	history := &runHistory{}
	history.after = func() {
		if history.reads == 1 {
			history.events = []*historypb.HistoryEvent{signalled(workflow.SignalPause)}
			_, err := h.Repo().ORM().Exec(context.Background(), `UPDATE workflows SET state = state, updated_at = now()`)
			require.NoError(t, err)
		}
	}
	chatID := startReport(t, h, history)
	run, err := store.LoadWorkflow(context.Background(), h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Paused(), run.Status)
	assert.Equal(t, 2, history.reads)
}

// A history that cannot be read is read again. One that never can be leaves the
// row paused, which a person can resume.
func TestWorkflowStatus_StartedReadsItsHistoryAgain(t *testing.T) {
	t.Parallel()
	pause := []*historypb.HistoryEvent{signalled(workflow.SignalPause)}
	for name, tc := range map[string]struct {
		history runHistory
		want    db.WorkflowStatus
	}{
		"paused":           {runHistory{failing: 2, events: pause}, db.Paused()},
		"an earlier run's": {runHistory{failing: 2}, db.Active()},
		"never readable":   {runHistory{failing: 9}, db.Paused()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := NewIdempotencyTestHelper(t)
			defer h.Cleanup()
			chatID := startReport(t, h, &tc.history)
			assert.Equal(t, 3, tc.history.reads)
			run, err := store.LoadWorkflow(context.Background(), h.Repo().ORM(), chatID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, run.Status)
			var notices int
			require.NoError(t, h.Repo().ORM().Bun().NewRaw(`SELECT count(*) FROM chat_updates WHERE chat_id = ? AND update_type = ?`,
				chatID, db.UpdateTypeWorkflowStatus).Scan(context.Background(), &notices))
			assert.Equal(t, 1, notices)
		})
	}
}
