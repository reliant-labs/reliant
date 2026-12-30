// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// asSoftware is how an answer nobody gave in person arrives: the command-line
// login's, or an end user's through the API (question node_answer.go).
func asSoftware(ctx context.Context) context.Context {
	return auth.WithCredential(ctx, auth.CredentialUnknown)
}

// An answer to a workflow step's question leaves the run that acts on it
// unattended by the same rule whether the asking run is still open, which is
// told so, or has ended, and a run is started.
func TestRunContinuation_WhoAnsweredCountsTheSameForAnOpenAndAnEndedRun(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	trigger := func(t *testing.T, f waitFixture) { launchByTrigger(t, f.ctx, f.repo, f.chatID) }
	for _, tc := range []struct {
		name       string
		chat       func(t *testing.T, f waitFixture)
		as         func(context.Context) context.Context
		unattended bool
	}{
		{name: "an automation's, the owner", chat: trigger, as: asPerson},
		{name: "an automation's, software", chat: trigger, as: asSoftware, unattended: true},
		{name: "an automation's, the command-line login", chat: trigger, as: asCLILogin, unattended: true},
		{name: "an automation's the owner wrote in, software", chat: func(t *testing.T, f waitFixture) {
			trigger(t, f)
			require.NoError(t, rowreads.Of(repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
		}, as: asSoftware},
		{name: "one started through the API, software", chat: func(t *testing.T, f waitFixture) { f.startedThroughTheAPI(t) }, as: asSoftware},
		{name: "a person's, software", chat: func(t *testing.T, f waitFixture) { f.launchedBy(t, core.TriggerEventKindChatStart, "") }, as: asSoftware},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := newWaitFixtureIn(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
			tc.chat(t, open)
			_, err := sendRunContinuation(tc.as(open.ctx), open.svc, continuationSend(open.chatID))
			require.NoError(t, err)
			require.Empty(t, open.temporal.runsStarted())
			wakes := open.temporal.threadWakes()
			require.Len(t, wakes, 1)
			require.True(t, wakes[0].ContinuesRun)
			assert.Equal(t, tc.unattended, wakes[0].LeavesUnattended, "the open run is told")

			ended := newWaitFixtureIn(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			// The answer carries no params: the run starts on the selection.
			seedSelection(t, ended.ctx, repo, ended.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
			tc.chat(t, ended)
			_, err = sendRunContinuation(tc.as(ended.ctx), ended.svc, continuationSend(ended.chatID))
			require.NoError(t, err)
			assert.Equal(t, tc.unattended, handedByStart(t, ended).unattended, "the run started")
		})
	}
}

// doorbellRecorder is a collabFixture's Temporal that keeps the wakes.
type doorbellRecorder struct {
	*inputCapturingTemporalClient
	wakes []threadwake.Signal
}

func (c *doorbellRecorder) SignalWorkflow(_ context.Context, _, _, _ string, arg interface{}) error {
	if wake, ok := arg.(threadwake.Signal); ok {
		c.wakes = append(c.wakes, wake)
	}
	return nil
}

// A chat member answers in person, but it is not their chat: an automation's
// run stays unattended, open or ended.
func TestRunContinuation_AMembersAnswerLeavesAnAutomationsRunUnattended(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	chatOf := func(t *testing.T, launch core.TriggerEventKind, status db.WorkflowStatus) *collabFixture {
		t.Helper()
		f := newCollabFixture(t, launch, status)
		f.deps.Questions = store.NewQuestionExtStore(f.repo.ORM())
		if launch.Unattended() {
			launchByTrigger(t, context.Background(), f.repo, f.chatID)
		}
		return f
	}
	for _, tc := range []struct {
		launch     core.TriggerEventKind
		sender     string
		unattended bool
	}{
		{core.TriggerEventKindSchedule, collabReply, true},
		{core.TriggerEventKindSchedule, collabOwner, false},
		{core.TriggerEventKindChatStart, collabReply, false},
	} {
		t.Run(string(tc.launch)+" "+tc.sender, func(t *testing.T) {
			open := chatOf(t, tc.launch, db.Active())
			doorbell := &doorbellRecorder{inputCapturingTemporalClient: open.temporal}
			open.deps.Temporal = doorbell
			_, err := sendRunContinuation(open.as(tc.sender), open.service(), open.reply(continuationAnswer, uuid.NewString()))
			require.NoError(t, err)
			require.Empty(t, open.temporal.inputs)
			require.Len(t, doorbell.wakes, 1)
			require.True(t, doorbell.wakes[0].ContinuesRun)
			assert.Equal(t, tc.unattended, doorbell.wakes[0].LeavesUnattended, "the open run is told")

			ended := chatOf(t, tc.launch, db.Completed())
			_, err = sendRunContinuation(ended.as(tc.sender), ended.service(), ended.reply(continuationAnswer, uuid.NewString()))
			require.NoError(t, err)
			require.Len(t, ended.temporal.inputs, 1)
			assert.Equal(t, tc.unattended, v2.IsUnattended(ended.temporal.inputs[0].Inputs), "the run started")
		})
	}
}

// The doorbell says whether the run a message a moment later would start is
// attended: the open run continues for it the same way.
func TestSendMessage_TheDoorbellSaysWhetherTheOwnerIsThere(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	sender := newWaitFixtureIn(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	for _, tc := range []struct {
		name string
		as   func(context.Context) context.Context
		// adopted says the owner has written in the chat.
		adopted, present bool
	}{
		{name: "the owner", as: asPerson, present: true},
		{name: "the command-line login", as: asCLILogin},
		{name: "another run", as: asRunOf(sender)},
		{name: "the owner, not for the first time", as: asPerson, adopted: true, present: true},
		{name: "the command-line login after the owner", as: asCLILogin, adopted: true, present: true},
		{name: "another run after the owner", as: asRunOf(sender), adopted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := func(status db.WorkflowStatus, temporal enums.WorkflowExecutionStatus) waitFixture {
				f := newWaitFixtureIn(t, repo, status, temporal)
				launchByTrigger(t, f.ctx, repo, f.chatID)
				if tc.adopted {
					require.NoError(t, rowreads.Of(repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
				}
				return f
			}
			open := chat(db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
			sendsMessage(t, tc.as(open.ctx), open)
			wakes := open.temporal.threadWakes()
			require.Len(t, wakes, 1)
			assert.Equal(t, tc.present, wakes[0].OwnerPresent, "the open run is told")

			if sentByRun(tc.as(open.ctx)) {
				return // starts no run
			}
			ended := chat(db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			sendsMessage(t, tc.as(ended.ctx), ended)
			assert.Equal(t, !tc.present, handedByStart(t, ended).unattended, "the run started")
		})
	}
}

// A chat member's message, in person but not in their chat, and a wait's
// result, which is nobody's, do not say so.
func TestDoorbell_NobodyButTheOwnerIsPresent(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	for sender, present := range map[string]bool{collabOwner: true, collabReply: false} {
		f := newCollabFixture(t, core.TriggerEventKindSchedule, db.Active())
		launchByTrigger(t, context.Background(), f.repo, f.chatID)
		doorbell := &doorbellRecorder{inputCapturingTemporalClient: f.temporal}
		f.deps.Temporal = doorbell
		_, err := f.service().SendMessage(f.as(sender), f.reply("one more thing", ""))
		require.NoError(t, err)
		require.Len(t, doorbell.wakes, 1)
		assert.Equal(t, present, doorbell.wakes[0].OwnerPresent, sender)
	}

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	launchByTrigger(t, f.ctx, f.repo, f.chatID)
	require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
	chat, err := f.svc.getChatForUser(f.ctx, f.chatID, "test-user")
	require.NoError(t, err)
	require.NoError(t, f.svc.notifyThreadWake(threadwake.WithoutQuestionYield(context.Background()), chat, f.threadID, threadwake.ReasonMailbox))
	wakes := f.temporal.threadWakes()
	require.Len(t, wakes, 1)
	assert.False(t, wakes[0].OwnerPresent, "a wait's result")
}

// Resume says on its wake whether the owner is there, by the rule a message's
// doorbell follows: for an open run the wake is all it gets.
func TestResumeChat_TheWakeSaysWhetherTheOwnerIsThere(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	for _, tc := range []struct {
		name string
		as   func(context.Context) context.Context
		// adopted says the owner has written in the chat.
		adopted, present bool
	}{
		{name: "the owner", as: asPerson, present: true},
		{name: "the command-line login", as: asCLILogin},
		{name: "another run", as: capacitywake.WithResumeByRun},
		{name: "the owner, not for the first time", as: asPerson, adopted: true, present: true},
		{name: "the command-line login after the owner", as: asCLILogin, adopted: true, present: true},
		{name: "another run after the owner", as: capacitywake.WithResumeByRun, adopted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWaitFixtureIn(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
			launchByTrigger(t, f.ctx, repo, f.chatID)
			if tc.adopted {
				require.NoError(t, rowreads.Of(repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
			}
			pressesResume(t, tc.as(f.ctx), f)
			require.Len(t, f.temporal.capacityWakes, 1)
			wake := f.temporal.capacityWakes[0]
			assert.True(t, wake.AllStopped)
			assert.Equal(t, tc.present, wake.OwnerPresent)

			require.NoError(t, f.svc.wakeChat(asPerson(f.ctx), &db.Chat{ID: f.chatID, UserID: "test-user", WorkflowID: &f.chatID}, "", "test"))
			assert.False(t, f.temporal.capacityWakes[1].OwnerPresent, "a wake for capacity asks nothing to go on that a person stopped")
		})
	}
}
