// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// An automation that fails every hour must notify once per failure streak, not
// once per failure (WORKFLOW_UI.md §6.4). A success ends the episode; a new
// failure after recovery notifies even within triggers.QuietWindow.

type streakFixture struct {
	t         *testing.T
	h         *IdempotencyTestHelper
	userID    string
	projectID string
	triggerID string
	clock     time.Time
}

func newStreakFixture(t *testing.T, notifyOnComplete bool) *streakFixture {
	t.Helper()
	return newStreakFixtureOfKind(t, core.TriggerKindSchedule, notifyOnComplete)
}

// newStreakFixtureOfKind is newStreakFixture for a stored trigger of any kind.
func newStreakFixtureOfKind(t *testing.T, kind core.TriggerKind, notifyOnComplete bool) *streakFixture {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	f := &streakFixture{
		t: t, h: h, userID: uuid.NewString(), projectID: uuid.NewString(),
		triggerID: uuid.NewString(), clock: time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Microsecond),
	}
	h.CreateTestProject(ctx, f.projectID, f.userID)
	cfg := json.RawMessage(`{}`)
	if kind == core.TriggerKindSchedule {
		cfg, _ = json.Marshal(core.ScheduleConfig{Interval: "1h"})
	}
	require.NoError(t, triggertest.Create(ctx, h.Repo(), &core.Trigger{
		ID: f.triggerID, UserID: f.userID, ProjectID: f.projectID, Name: "hourly",
		Kind: kind, Enabled: true, Workflow: "wf", DaemonID: "d1",
		Presets: map[string]string{}, Params: map[string]any{}, Config: cfg,
		NotifyOnComplete: notifyOnComplete,
		CreatedAt:        f.clock, UpdatedAt: f.clock,
	}))
	return f
}

// storedTriggerKinds are the kinds of stored trigger. Each fires unattended,
// so each one's runs are governed by the trigger's notification policy.
var storedTriggerKinds = []core.TriggerKind{
	core.TriggerKindSchedule, core.TriggerKindWebhook, core.TriggerKindIntegration, core.TriggerKindWorkflowEvent,
}

// launch creates a scheduled run (chat + root workflow + launched event) in the
// given state and returns its chat id. Each call is one hour after the last.
func (f *streakFixture) launch(kind core.TriggerEventKind, status db.WorkflowStatus) string {
	f.t.Helper()
	ctx := context.Background()
	f.clock = f.clock.Add(time.Hour)
	chatID := uuid.NewString()
	// Not h.CreateTestChat: it also makes a shared "0" thread, so a second chat
	// in the same database would collide.
	require.NoError(f.t, rowreads.Of(f.h.Repo()).CreateChat(ctx, &db.Chat{ID: chatID, ProjectID: f.projectID, UserID: f.userID}))
	_, err := rowreads.Of(f.h.Repo()).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID})
	require.NoError(f.t, err)
	require.NoError(f.t, rowreads.WorkflowsOf(f.h.Repo()).CreateWorkflow(ctx, &db.Workflow{
		ID: chatID, ChatID: chatID, WorkflowName: "builtin://agent", Thread: chatID, Status: status,
	}))
	// chats_with_activity derives the run's display state through
	// chats.workflow_id; without it every run reads as queued.
	_, err = f.h.DB().ExecContext(ctx, `UPDATE chats SET workflow_id = $1 WHERE id = $2`, chatID, chatID)
	require.NoError(f.t, err)
	tid := f.triggerID
	created, err := rowreads.Of(f.h.Repo()).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &tid, UserID: f.userID, Kind: kind,
		DedupeKey: "dd-" + chatID, OccurredAt: f.clock, Payload: map[string]any{},
		Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: f.clock,
	})
	require.NoError(f.t, err)
	require.True(f.t, created)
	return chatID
}

// finish reports the terminal status of the chat's launch run — the run its
// launch started — through the activity and returns the chat's unread flag and
// the notify reason.
func (f *streakFixture) finish(chatID, status string) (bool, string) {
	f.t.Helper()
	return f.report(chatID, status, true)
}

// reply runs a turn a person started by replying in chatID — a fresh run of
// the same root workflow, without the launch mark — to the terminal status,
// and returns the chat's unread flag and the notify reason.
func (f *streakFixture) reply(chatID, status string) (bool, string) {
	f.t.Helper()
	ctx := context.Background()
	require.NoError(f.t, rowreads.WithRepo(f.h.Repo()).UpdateChatUnread(ctx, chatID, false, "opened"))
	in := WorkflowStatusInput{ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Status: "started", Thread: chatID}
	var out WorkflowStatusOutput
	require.NoError(f.t, f.h.ExecuteActivity(NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(f.t, f.h.Repo()))).Execute, in, &out))
	return f.report(chatID, status, false)
}

func (f *streakFixture) report(chatID, status string, launchRun bool) (bool, string) {
	f.t.Helper()
	ctx := context.Background()
	in := WorkflowStatusInput{
		ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Status: status, Thread: chatID,
		LaunchRun: launchRun,
	}
	var out WorkflowStatusOutput
	require.NoError(f.t, f.h.ExecuteActivity(NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(f.t, f.h.Repo()))).Execute, in, &out))
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), chatID)
	require.NoError(f.t, err)
	reason := ""
	updates, err := chatupdates.Over(f.h.Repo()).GetUserUpdatesSince(ctx, f.userID, 0, 200)
	require.NoError(f.t, err)
	for _, u := range updates {
		var data struct {
			Reason string `json:"reason"`
			Unread *bool  `json:"unread"`
			ChatID string `json:"chat_id"`
		}
		if json.Unmarshal(u.Data, &data) == nil && data.Unread != nil && *data.Unread && data.ChatID == chatID {
			reason = data.Reason
		}
	}
	return chat.Unread, reason
}

// Every kind of automation pages once per failure streak, not only a schedule:
// a webhook that fails on each delivery is the same 24-pages-a-day problem.
func TestWorkflowStatus_AutomationFailureNotifiesOncePerStreak(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	for _, kind := range storedTriggerKinds {
		t.Run(string(kind), func(t *testing.T) {
			f := newStreakFixtureOfKind(t, kind, false)
			ev := kind.EventKind()

			first := f.launch(ev, db.Active())
			unread, reason := f.finish(first, "failed")
			assert.True(t, unread, "the first failure of a streak notifies")
			assert.Equal(t, "workflow_failed", reason)

			second := f.launch(ev, db.Active())
			unread, _ = f.finish(second, "failed")
			assert.False(t, unread, "a consecutive failure of the same automation does not notify again")

			third := f.launch(ev, db.Active())
			unread, _ = f.finish(third, "failed")
			assert.False(t, unread, "nor does the third")

			ok := f.launch(ev, db.Active())
			f.finish(ok, "completed")

			// Recovery ends the episode. A subsequent failure is a new
			// transition even within the earlier failure's quiet window.
			afterSuccess := f.launch(ev, db.Active())
			unread, reason = f.finish(afterSuccess, "failed")
			assert.True(t, unread, "a new failure after recovery notifies")
			assert.Equal(t, "workflow_failed", reason)

			// A day without a failure: the next one is news again.
			f.finish(f.launch(ev, db.Active()), "completed")
			f.clock = f.clock.Add(triggers.QuietWindow)
			afterQuiet := f.launch(ev, db.Active())
			unread, reason = f.finish(afterQuiet, "failed")
			assert.True(t, unread, "the first failure after a quiet day notifies again")
			assert.Equal(t, "workflow_failed", reason)
		})
	}
}

func TestWorkflowStatus_StreakIsPerAutomation(t *testing.T) {
	t.Parallel()

	f := newStreakFixture(t, false)
	other := newStreakFixtureOn(t, f, "other")

	f.finish(f.launch(core.TriggerEventKindSchedule, db.Active()), "failed")
	unread, _ := f.finish(other.launch(core.TriggerEventKindSchedule, db.Active()), "failed")
	assert.True(t, unread, "another automation's failure is its own first failure")
}

// newStreakFixtureOn adds a second trigger for the same user and project.
func newStreakFixtureOn(t *testing.T, base *streakFixture, name string) *streakFixture {
	t.Helper()
	other := *base
	other.triggerID = uuid.NewString()
	cfg, _ := json.Marshal(core.ScheduleConfig{Interval: "1h"})
	require.NoError(t, triggertest.Create(context.Background(), base.h.Repo(), &core.Trigger{
		ID: other.triggerID, UserID: base.userID, ProjectID: base.projectID, Name: name,
		Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "wf", DaemonID: "d1",
		Presets: map[string]string{}, Params: map[string]any{}, Config: cfg,
		CreatedAt: base.clock, UpdatedAt: base.clock,
	}))
	return &other
}

func TestWorkflowStatus_AgentStartedFailureAlwaysNotifies(t *testing.T) {
	t.Parallel()

	f := newStreakFixture(t, false)
	for i := 0; i < 3; i++ {
		chatID := f.launch(core.TriggerEventKindAgentStartRun, db.Active())
		unread, reason := f.finish(chatID, "failed")
		assert.True(t, unread, "agent-started failure %d notifies", i)
		assert.Equal(t, "workflow_failed", reason)
	}
}

func TestWorkflowStatus_InteractiveFailureAlwaysNotifiesAfterScheduleFailures(t *testing.T) {
	t.Parallel()

	f := newStreakFixture(t, false)
	f.finish(f.launch(core.TriggerEventKindSchedule, db.Active()), "failed")
	for i := 0; i < 2; i++ {
		chatID := f.launch(core.TriggerEventKindChatStart, db.Active())
		unread, _ := f.finish(chatID, "failed")
		assert.True(t, unread, "interactive failure %d notifies", i)
	}
}

// "Notify me when it finishes" is offered on every automation, and honoured on
// every one: a webhook's or provider event's run is no less worth hearing about.
func TestWorkflowStatus_NotifyOnCompleteOptIn(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	for _, kind := range storedTriggerKinds {
		for _, tc := range []struct {
			name       string
			optIn      bool
			wantUnread bool
		}{
			{"opted in notifies on completion", true, true},
			{"not opted in stays silent", false, false},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				f := newStreakFixtureOfKind(t, kind, tc.optIn)
				unread, reason := f.finish(f.launch(kind.EventKind(), db.Active()), "completed")
				assert.Equal(t, tc.wantUnread, unread)
				if tc.wantUnread {
					assert.Equal(t, "workflow_completed", reason)
				}
			})
		}
	}
}

// adopt takes the run into the owner's chats, as replying from the run page does.
func (f *streakFixture) adopt(chatID string) {
	f.t.Helper()
	owned, err := rowreads.WithRepo(f.h.Repo()).SetChatAdopted(context.Background(), chatID, f.userID, true)
	require.NoError(f.t, err)
	require.True(f.t, owned)
}

// A person replying in a chat a trigger launched is waiting on their own turn,
// whatever the trigger's policy says: the reply's finish notifies the way a
// chat's does, and its failure always notifies — the streak is the trigger's.
func TestWorkflowStatus_APersonsReplyInAnAutomationsChatIsAttended(t *testing.T) {
	t.Parallel()

	for _, kind := range []core.TriggerKind{core.TriggerKindSchedule, core.TriggerKindWebhook} {
		t.Run(string(kind), func(t *testing.T) {
			f := newStreakFixtureOfKind(t, kind, false) // opted out of completions
			ev := kind.EventKind()

			// The trigger's own runs: a failure streak two long.
			f.finish(f.launch(ev, db.Active()), "failed")
			chatID := f.launch(ev, db.Active())
			unread, _ := f.finish(chatID, "failed")
			require.False(t, unread, "the trigger's second failure is collapsed into its streak")
			f.adopt(chatID)

			unread, reason := f.reply(chatID, "completed")
			assert.True(t, unread, "a person's reply notifies when it completes, like a chat")
			assert.Equal(t, "workflow_completed", reason)

			unread, reason = f.reply(chatID, "failed")
			assert.True(t, unread, "a person's failed reply notifies, mid-streak")
			assert.Equal(t, "workflow_failed", reason)
		})
	}
}

// The runs a trigger fires still follow its policy, and a person's turns in its
// chats can neither end its failure streak nor start one.
func TestWorkflowStatus_APersonsReplyNeitherEndsNorJoinsTheTriggersStreak(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	for _, kind := range []core.TriggerKind{core.TriggerKindSchedule, core.TriggerKindWebhook} {
		t.Run(string(kind)+"/a successful reply does not end the streak", func(t *testing.T) {
			f := newStreakFixtureOfKind(t, kind, false)
			ev := kind.EventKind()
			failed := f.launch(ev, db.Active())
			f.finish(failed, "failed")
			f.adopt(failed)
			f.reply(failed, "completed")

			unread, _ := f.finish(f.launch(ev, db.Active()), "failed")
			assert.False(t, unread, "the trigger's next failure is still mid-streak: the person's success was not the automation's")
		})
		t.Run(string(kind)+"/a failed reply does not start one", func(t *testing.T) {
			f := newStreakFixtureOfKind(t, kind, false)
			ev := kind.EventKind()
			ok := f.launch(ev, db.Active())
			f.finish(ok, "completed")
			f.adopt(ok)
			f.reply(ok, "failed")

			unread, reason := f.finish(f.launch(ev, db.Active()), "failed")
			assert.True(t, unread, "the trigger's first failure after its own success notifies, whatever a person's turn did since")
			assert.Equal(t, "workflow_failed", reason)
		})
	}
}

// The agent that started a run gets its result, so its finish is silent; a
// person who then replies in that run is waiting on their own turn.
func TestWorkflowStatus_APersonsReplyInAnAgentsRunNotifies(t *testing.T) {
	t.Parallel()

	f := newStreakFixture(t, false)
	chatID := f.launch(core.TriggerEventKindAgentStartRun, db.Active())
	unread, _ := f.finish(chatID, "completed")
	require.False(t, unread, "the agent's own run reports to the agent")

	unread, reason := f.reply(chatID, "completed")
	assert.True(t, unread, "a person's reply notifies")
	assert.Equal(t, "workflow_completed", reason)
}

// Someone waiting on an attended run is told, whatever trigger its launch
// names: a human's chat or builder test always notifies, an agent's start_run
// reports to the agent and never repeats-silences a failure. The trigger's
// policy — here opted OUT of completions, with a failure streak already
// running — speaks only for runs nobody is behind.
func TestWorkflowStatus_AttendedRunIgnoresTheTriggersPolicy(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	for _, tc := range []struct {
		kind           core.TriggerEventKind
		wantCompletion bool
	}{
		{core.TriggerEventKindChatStart, true},
		{core.TriggerEventKindBuilderTest, true},
		{core.TriggerEventKindAgentStartRun, false},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			f := newStreakFixture(t, false)
			f.finish(f.launch(core.TriggerEventKindSchedule, db.Active()), "failed")
			f.finish(f.launch(core.TriggerEventKindSchedule, db.Active()), "failed")

			// Failure first: a completed run would end the streak.
			unread, reason := f.finish(f.launch(tc.kind, db.Active()), "failed")
			assert.True(t, unread, "an attended failure always notifies, mid-streak or not")
			assert.Equal(t, "workflow_failed", reason)

			unread, _ = f.finish(f.launch(tc.kind, db.Active()), "completed")
			assert.Equal(t, tc.wantCompletion, unread, "completion follows who is waiting, not NotifyOnComplete")
		})
	}
}

// A run that ends on a node declaring `outcome: failure` finished its Temporal
// execution ("completed") but did not do its job. The firing's run_status is
// what trigger health, failure streaks and the inbox read, so it must say
// "failed" — a reviewer that never posted its review was recorded as
// completed, and the automation read green while doing nothing.
func TestWorkflowStatus_FailureOutcomeRecordsTheFiringAsFailed(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	cases := []struct {
		name, status, outcome, want string
	}{
		{"completed with failure outcome", "completed", "failure", core.TriggerRunFailed},
		{"completed with success outcome", "completed", "success", core.TriggerRunCompleted},
		{"completed with no declared outcome", "completed", "", core.TriggerRunCompleted},
		{"failed", "failed", "", core.TriggerRunFailed},
		{"cancelled", "cancelled", "", core.TriggerRunCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStreakFixtureOfKind(t, core.TriggerKindIntegration, false)
			chatID := f.launch(core.TriggerEventKindIntegration, db.Active())

			var out WorkflowStatusOutput
			require.NoError(t, f.h.ExecuteActivity(NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, f.h.Repo()))).Execute, WorkflowStatusInput{
				ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://agent", Thread: chatID,
				Status: tc.status, Outcome: tc.outcome, LaunchRun: true,
			}, &out))

			var got string
			require.NoError(t, f.h.DB().QueryRow(`SELECT run_status FROM trigger_events WHERE chat_id = $1`, chatID).Scan(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}
