// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

type pausedForMachineFixture struct {
	h          *IdempotencyTestHelper
	activity   *WorkflowStatusActivity
	chatID     string
	workflowID string
}

func newPausedForMachineFixture(t *testing.T) pausedForMachineFixture {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	userID, projectID := uuid.NewString(), uuid.NewString()
	chatID, workflowID := uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{
		ID: workflowID, ChatID: chatID, WorkflowName: "builtin://chat", Thread: chatID, Status: db.Active(),
	}))
	return pausedForMachineFixture{h: h, activity: NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo()))), chatID: chatID, workflowID: workflowID}
}

func (f pausedForMachineFixture) report(t *testing.T, status string, opts func(*WorkflowStatusInput)) {
	t.Helper()
	input := WorkflowStatusInput{ChatID: f.chatID, WorkflowID: f.workflowID, WorkflowName: "builtin://chat", Status: status, Thread: f.chatID}
	if opts != nil {
		opts(&input)
	}
	var out WorkflowStatusOutput
	require.NoError(t, f.h.ExecuteActivity(f.activity.Execute, input, &out))
	require.True(t, out.Success)
}

func (f pausedForMachineFixture) marked(t *testing.T) bool {
	t.Helper()
	var marked bool
	require.NoError(t, f.h.sqlDB.QueryRow(
		`SELECT paused_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, f.chatID).Scan(&marked))
	return marked
}

// The breaker's pause marks the chat, and the row it lists reads paused: the
// pair queueddelivery resumes on a machine connect.
func TestWorkflowStatus_BreakerPauseMarksChatPausedForMachine(t *testing.T) {
	t.Parallel()

	f := newPausedForMachineFixture(t)

	f.report(t, "paused", func(in *WorkflowStatusInput) { in.PausedForMachine = true })

	assert.True(t, f.marked(t))
	wf, err := store.LoadWorkflow(context.Background(), f.h.Repo().ORM(), f.workflowID)
	require.NoError(t, err)
	assert.Equal(t, db.Paused(), wf.Status)
}

// Any resume clears the mark — whatever resumed it — so a user who retried
// before the machine came back is not resumed a second time.
func TestWorkflowStatus_ResumeClearsPausedForMachine(t *testing.T) {
	t.Parallel()

	f := newPausedForMachineFixture(t)
	f.report(t, "paused", func(in *WorkflowStatusInput) { in.PausedForMachine = true })
	require.True(t, f.marked(t))

	f.report(t, "started", func(in *WorkflowStatusInput) { in.Resumed = true })

	assert.False(t, f.marked(t))
}

// A pause that is not the breaker's (the user's, a rate limit) carries no mark
// and clears a stale one: it must not be undone by a machine connecting.
func TestWorkflowStatus_OtherPauseIsNotPausedForMachine(t *testing.T) {
	t.Parallel()

	f := newPausedForMachineFixture(t)
	f.report(t, "paused", func(in *WorkflowStatusInput) { in.PausedForMachine = true })
	require.True(t, f.marked(t))

	f.report(t, "paused", nil)

	assert.False(t, f.marked(t))
}

// A nested workflow's report says nothing about the root run: it neither
// sets nor clears the chat's mark.
func TestWorkflowStatus_ChildReportDoesNotClearPausedForMachine(t *testing.T) {
	t.Parallel()

	f := newPausedForMachineFixture(t)
	f.report(t, "paused", func(in *WorkflowStatusInput) { in.PausedForMachine = true })
	childID := uuid.NewString()
	require.NoError(t, rowreads.WorkflowsOf(f.h.Repo()).CreateWorkflow(context.Background(), &db.Workflow{
		ID: childID, ParentID: &f.workflowID, ChatID: f.chatID, WorkflowName: "builtin://agent", Thread: childID, Status: db.Active(),
	}))

	var out WorkflowStatusOutput
	require.NoError(t, f.h.ExecuteActivity(f.activity.Execute, WorkflowStatusInput{
		ChatID: f.chatID, WorkflowID: childID, WorkflowName: "builtin://agent", Status: "started",
		ParentWorkflowID: f.workflowID, Thread: childID,
	}, &out))

	assert.True(t, f.marked(t))
}

// signalledRun is a Temporal whose run takes every signal.
type signalledRun struct{ client.Client }

func (signalledRun) SignalWorkflow(context.Context, string, string, string, interface{}) error {
	return nil
}

// A person's pause clears the mark and the run's own report sets it, in
// whichever order they arrive. The run reports "paused" once more, without the
// mark, when the person's pause came during its report; so in every order the
// mark is gone in the end. A mark that stayed behind is cleared by the next
// resume, and by the next pause.
func TestWorkflowStatus_APersonsPauseEndsWithoutTheMark(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		steps []string
		want  bool
	}{
		"the person after the run's report":        {[]string{"marked", "pause"}, false},
		"the person during the run's report":       {[]string{"pause", "marked", "unmarked"}, false},
		"the person again after the second report": {[]string{"pause", "marked", "unmarked", "pause"}, false},
		"the person between the two reports":       {[]string{"marked", "pause", "unmarked"}, false},
		"left behind":                              {[]string{"pause", "marked"}, true},
		"left behind, then resumed":                {[]string{"pause", "marked", "resume"}, false},
		"left behind, then paused again":           {[]string{"pause", "marked", "pause"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPausedForMachineFixture(t)
			ctx := context.Background()
			pause := workflow.NewPauseService(workflow.PauseServiceDeps{
				Temporal: signalledRun{}, Store: rowreads.WithRepo(f.h.Repo()),
				Workflows: store.NewWorkflowExtStore(f.h.Repo().ORM()), MachinePause: store.NewChatExtStore(f.h.Repo().ORM()),
			})
			for _, step := range tc.steps {
				switch step {
				case "marked":
					f.report(t, "paused", func(in *WorkflowStatusInput) { in.PausedForMachine = true })
				case "unmarked":
					f.report(t, "paused", nil)
				case "pause":
					require.NoError(t, pause.PauseWorkflow(ctx, f.workflowID, f.chatID, "manual"))
				case "resume":
					require.NoError(t, pause.ResumeWorkflow(ctx, f.workflowID, f.chatID, nil))
				}
			}
			assert.Equal(t, tc.want, f.marked(t))
		})
	}
}
