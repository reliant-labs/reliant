// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// Who sends or presses, as the request's context says it. Each acts under the
// owner's user id.
func asPerson(ctx context.Context) context.Context {
	return auth.WithCredential(ctx, auth.CredentialSession)
}

func asCLILogin(ctx context.Context) context.Context {
	return auth.WithCredential(ctx, auth.CredentialAccessToken)
}

// asRunOf is how the send_to_run of sender's run arrives: in the worker, which
// has no request and so no credential.
func asRunOf(sender waitFixture) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		return db.WithMessageOrigin(ctx, db.MessageOrigin{ThreadID: sender.threadID, Kind: core.AgentMessageKindRunMessage})
	}
}

// handedToRun is what one entry point gave the chat's run.
type handedToRun struct {
	session string
	// started says a run was started, unattended that it was started so.
	started, unattended bool
}

// handedByStart is the session the one run started, and how it was started.
func handedByStart(t *testing.T, f waitFixture) handedToRun {
	t.Helper()
	runs := f.temporal.runsStarted()
	require.Len(t, runs, 1)
	return handedToRun{session: runs[0].input.ExecContext.UserJWT, started: true, unattended: v2.IsUnattended(runs[0].input.Inputs)}
}

func handedByDoorbell(t *testing.T, f waitFixture) handedToRun {
	t.Helper()
	wakes := f.temporal.threadWakes()
	require.Len(t, wakes, 1)
	require.Empty(t, f.temporal.runsStarted())
	return handedToRun{session: wakes[0].UserJWT}
}

func handedByResume(t *testing.T, f waitFixture) handedToRun {
	t.Helper()
	require.Len(t, f.pause.resumed, 1)
	require.Empty(t, f.temporal.runsStarted())
	return handedToRun{session: f.pause.resumed[0]}
}

func handedByCapacityWake(t *testing.T, f waitFixture) handedToRun {
	t.Helper()
	require.Len(t, f.temporal.capacityWakes, 1)
	return handedToRun{session: f.temporal.capacityWakes[0].UserJWT}
}

// handedByAnswer is the session the answer to a question carried.
func handedByAnswer(t *testing.T, f waitFixture) handedToRun {
	t.Helper()
	require.Len(t, f.pause.answered, 1)
	answer, ok := f.pause.answered[0].(map[string]interface{})
	require.True(t, ok)
	session, _ := answer[auth.SessionSignalKey].(string)
	return handedToRun{session: session}
}

func sendsMessage(t *testing.T, ctx context.Context, f waitFixture) {
	t.Helper()
	_, err := f.svc.SendMessage(ctx, sendMessageRequest(t, f.chatID, "one more thing"))
	require.NoError(t, err)
}

func queuesTo(t *testing.T, ctx context.Context, f waitFixture, threadID string) {
	t.Helper()
	resp, err := f.svc.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{ChatId: f.chatID, ThreadId: threadID, Message: "one more thing"}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success, resp.Msg.Message)
}

func pressesResume(t *testing.T, ctx context.Context, f waitFixture) {
	t.Helper()
	_, err := f.svc.ResumeChat(ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: f.chatID}))
	require.NoError(t, err)
}

// stoppedAgent is a sub-agent of f's chat that stopped on an error; its thread.
func (f waitFixture) stoppedAgent(t *testing.T) string {
	t.Helper()
	child, now := uuid.NewString(), time.Now().UTC()
	_, err := rowreads.Of(f.repo).CreateThread(f.ctx, &db.Thread{
		ID: child, ChatID: f.chatID, ParentThreadID: &f.threadID, Origin: db.ThreadOriginSpawn,
		Status: db.ThreadStatusRunning, CreatedAt: now, WorkflowID: &child,
	})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(f.ctx, f.repo.ORM(), &db.ContextWindow{ID: uuid.NewString(), ThreadID: child, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(f.ctx, &db.Workflow{
		ID: child, ChatID: f.chatID, WorkflowName: "builtin://agent", Thread: child, ParentID: &f.threadID, Status: db.Active(), CreatedAt: now,
	}))
	fx := sendAgentMessageFixture{chatID: f.chatID, rootThreadID: f.threadID, childThreadID: child}
	stopSubAgent(t, f.repo, f.ctx, fx, db.ThreadStatusFailed, db.Failed())
	stoppedSpawnRun(t, f.repo, f.ctx, fx, "tc-"+child)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	return child
}

// Whatever a request does to a chat's run, it hands the run the owner's
// session in a chat nobody attends only when the owner did it, signed in as a
// person: their first message there included. The CLI login and another run
// hand it none, and a run started for them is unattended. A person's chat goes
// on as before, whoever does it. A run that has ended refuses another run's
// message, and is handed nothing.
func TestHandedSession_EveryWayToReachARun(t *testing.T) {
	testkit.Slow(t, "every way to reach a run, for every caller, over pgtest's Postgres")
	holdOwnersSession(t)
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	const (
		completed = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
		failed    = enums.WORKFLOW_EXECUTION_STATUS_FAILED
		running   = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	)
	asAnotherRun := asRunOf(newWaitFixtureIn(t, repo, db.Active(), running))
	for _, way := range []struct {
		name     string
		root     db.WorkflowStatus
		temporal enums.WorkflowExecutionStatus
		setup    func(t *testing.T, f waitFixture)
		do       func(t *testing.T, ctx context.Context, f waitFixture)
		handed   func(t *testing.T, f waitFixture) handedToRun
		// refusesRuns: another run's message is not delivered.
		refusesRuns bool
	}{
		{name: "SendMessage to an ended run starts the next", root: db.Completed(), temporal: completed, do: sendsMessage, handed: handedByStart, refusesRuns: true},
		{name: "SendMessage to a run that is working", root: db.Active(), temporal: running, do: sendsMessage, handed: handedByDoorbell},
		{name: "SendMessage to a paused run", root: db.Paused(), temporal: running, do: sendsMessage, handed: func(t *testing.T, f waitFixture) handedToRun {
			byResume := handedByResume(t, f)
			for _, wake := range f.temporal.threadWakes() {
				require.Equal(t, byResume.session, wake.UserJWT, "the doorbell after the resume")
			}
			return byResume
		}},
		{name: "SendMessage to a failed run that still replays", root: db.Failed(), temporal: failed,
			setup: func(_ *testing.T, f waitFixture) { f.pause.replays = true }, do: sendsMessage, handed: handedByResume, refusesRuns: true},
		{name: "SendMessage to a run Temporal has lost", root: db.Active(), temporal: running,
			setup: func(_ *testing.T, f waitFixture) { f.temporal.gone = true }, do: sendsMessage, handed: handedByStart, refusesRuns: true},
		{name: "SendMessage answers the question a failed run died on", root: db.Failed(), temporal: failed,
			setup: func(t *testing.T, f waitFixture) {
				require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(f.ctx, &db.Question{
					ID: uuid.NewString(), ChatID: f.chatID, WorkflowID: f.threadID, TemporalWorkflowID: f.threadID,
					ThreadID: f.threadID, StepID: "execute_tools", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
				}))
			}, do: sendsMessage, handed: handedByAnswer, refusesRuns: true},
		{name: "SendAgentMessage to an ended run starts the next", root: db.Completed(), temporal: completed,
			do: func(t *testing.T, ctx context.Context, f waitFixture) { queuesTo(t, ctx, f, f.threadID) }, handed: handedByStart},
		{name: "SendAgentMessage to a run that is working", root: db.Active(), temporal: running,
			do: func(t *testing.T, ctx context.Context, f waitFixture) { queuesTo(t, ctx, f, f.threadID) }, handed: handedByDoorbell},
		{name: "SendAgentMessage to a stopped sub-agent of an ended run", root: db.Completed(), temporal: completed,
			do: func(t *testing.T, ctx context.Context, f waitFixture) { queuesTo(t, ctx, f, f.stoppedAgent(t)) }, handed: handedByStart},
		{name: "CompactChat of an ended run", root: db.Completed(), temporal: completed,
			setup: func(t *testing.T, f waitFixture) {
				f.svc.deps.LastRequests = store.NewThreadRequestSnapshotExtStore(f.repo.ORM())
				require.NoError(t, store.PutThreadRequestSnapshot(f.ctx, f.repo.ORM(), f.threadID, "{}", time.Now()))
			},
			do: func(t *testing.T, ctx context.Context, f waitFixture) {
				_, err := f.svc.CompactChat(ctx, connect.NewRequest(&reliantv1.CompactChatRequest{ChatId: f.chatID, ThreadId: f.threadID}))
				require.NoError(t, err)
			}, handed: handedByStart},
		{name: "ResumeChat of a paused run", root: db.Paused(), temporal: running, do: pressesResume,
			handed: func(t *testing.T, f waitFixture) handedToRun {
				byResume := handedByResume(t, f)
				require.Equal(t, byResume, handedByCapacityWake(t, f), "the resume and the wake after it")
				return byResume
			}},
		{name: "ResumeChat of a run that is working", root: db.Active(), temporal: running, do: pressesResume, handed: handedByCapacityWake},
		{name: "RetryUsageLimitWait", root: db.Active(), temporal: running,
			do: func(t *testing.T, ctx context.Context, f waitFixture) {
				resp, err := f.svc.RetryUsageLimitWait(ctx, connect.NewRequest(&reliantv1.RetryUsageLimitWaitRequest{ChatId: f.chatID}))
				require.NoError(t, err)
				require.True(t, resp.Msg.Woken)
			}, handed: handedByCapacityWake},
	} {
		for _, who := range []struct {
			name       string
			as         func(context.Context) context.Context
			automation bool
			hands      bool
		}{
			{name: "the owner in an automation's chat", as: asPerson, automation: true, hands: true},
			{name: "the CLI login in an automation's chat", as: asCLILogin, automation: true},
			{name: "another run in an automation's chat", as: asAnotherRun, automation: true},
			{name: "the CLI login in a person's chat", as: asCLILogin, hands: true},
			{name: "another run in a person's chat", as: asAnotherRun, hands: true},
		} {
			t.Run(way.name+"/"+who.name, func(t *testing.T) {
				f := newWaitFixtureIn(t, repo, way.root, way.temporal)
				if who.automation {
					launchByTrigger(t, f.ctx, f.repo, f.chatID)
				}
				if way.setup != nil {
					way.setup(t, f)
				}
				ctx := who.as(f.ctx)
				if way.refusesRuns && sentByRun(ctx) {
					_, err := f.svc.SendMessage(ctx, sendMessageRequest(t, f.chatID, "one more thing"))
					require.ErrorIs(t, err, core.ErrRunNotLive)
					assert.Empty(t, f.temporal.runsStarted())
					assert.Empty(t, f.pause.resumed)
					assert.Empty(t, f.pause.answered)
					return
				}

				way.do(t, ctx, f)

				got := way.handed(t, f)
				want := ""
				if who.hands {
					want = heldSession
				}
				assert.Equal(t, want, got.session, "session")
				assert.Equal(t, got.started && !who.hands, got.unattended, "unattended")
			})
		}
	}
}

// A chat member's message hands an automation's run nobody's session, and the
// run it starts there is unattended.
func TestHandedSession_AMembersMessageInAnAutomationsChatHandsNone(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindSchedule, db.Completed())
	launchByTrigger(t, context.Background(), f.repo, f.chatID)
	auth.SetUserJWT(collabOwner, "owner-session")
	auth.SetUserJWT(collabReply, "member-session")
	t.Cleanup(func() { auth.SetUserJWT(collabOwner, ""); auth.SetUserJWT(collabReply, "") })

	_, err := f.service().SendMessage(f.as(collabReply), f.reply("hi", ""))

	require.NoError(t, err)
	require.Len(t, f.temporal.inputs, 1)
	assert.Empty(t, f.temporal.inputs[0].ExecContext.UserJWT)
	assert.True(t, v2.IsUnattended(f.temporal.inputs[0].Inputs))
}

// startedThroughTheAPI makes f's chat one RunService.StartRun opened without a
// message: agent.start_run, naming no parent.
func (f waitFixture) startedThroughTheAPI(t *testing.T) {
	t.Helper()
	created, err := rowreads.Of(f.repo).CreateTriggerEvent(f.ctx, &core.TriggerEvent{
		ID: uuid.NewString(), UserID: "test-user", Kind: core.TriggerEventKindAgentStartRun, DedupeKey: f.chatID,
		OccurredAt: time.Now(), Payload: map[string]any{}, Outcome: core.TriggerEventLaunched, ChatID: &f.chatID, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.True(t, created)
}

// A run started through the API gets its owner's session only from the owner
// in person, when it starts and when a message starts it again. It is not
// unattended: whoever started it answers what it asks.
func TestHandedSession_ARunStartedThroughTheAPI(t *testing.T) {
	for _, who := range []struct {
		name  string
		as    func(context.Context) context.Context
		hands bool
	}{
		{name: "the owner", as: asPerson, hands: true},
		{name: "the CLI login", as: asCLILogin},
	} {
		t.Run("started by "+who.name, func(t *testing.T) {
			e := newStartDaemonEnv(t)
			_, err := e.svc.StartWorkflow(who.as(e.ctx), connect.NewRequest(&reliantv1.StartChatRequest{
				ProjectId: e.projectID, Workflow: "builtin://agent",
				WorkflowParams: sendMessageRequest(t, "", "").Msg.WorkflowParams,
			}))
			require.NoError(t, err)
			require.Len(t, e.temporal.inputs, 1)
			assert.Equal(t, map[bool]string{true: "user-jwt"}[who.hands], e.temporal.inputs[0].ExecContext.UserJWT)
			assert.False(t, v2.IsUnattended(e.temporal.inputs[0].Inputs))
		})
		t.Run("started again by "+who.name, func(t *testing.T) {
			holdOwnersSession(t)
			f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			f.startedThroughTheAPI(t)

			sendsMessage(t, who.as(f.ctx), f)

			assert.Equal(t, handedToRun{session: map[bool]string{true: heldSession}[who.hands], started: true}, handedByStart(t, f))
		})
	}
}

// The owner's message to an agent of an automation's chat is their turn there,
// as one sent with SendMessage is. The CLI login's and a hidden one (their
// answer to an async question) are none, nor is one that could not be queued.
func TestSendAgentMessage_PersonTurn(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	for _, tc := range []struct {
		name string
		as   func(context.Context) context.Context
		want bool
	}{
		{name: "the owner", as: asPerson, want: true},
		{name: "the CLI login", as: asCLILogin},
		{name: "the owner's hidden answer", as: func(ctx context.Context) context.Context { return db.WithLLMOnlyDelivery(asPerson(ctx)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
			launchByTrigger(t, f.ctx, f.repo, f.chatID)

			queuesTo(t, tc.as(f.ctx), f, f.threadID)

			assert.Equal(t, tc.want, f.ownerTookATurn(t))
		})
	}
	t.Run("the owner's, when it cannot be queued", func(t *testing.T) {
		f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		launchByTrigger(t, f.ctx, f.repo, f.chatID)
		f.svc.deps.Mailbox = &MockMailbox{EnqueueAgentMessageFunc: func(context.Context, *db.AgentMessage) error { return errors.New("db down") }}

		_, err := f.svc.SendAgentMessage(asPerson(f.ctx), connect.NewRequest(&reliantv1.SendAgentMessageRequest{ChatId: f.chatID, ThreadId: f.threadID, Message: "one more thing"}))

		require.Error(t, err)
		assert.False(t, f.ownerTookATurn(t), "the turn is recorded with the message or not at all")
	})
}

func (f waitFixture) ownerTookATurn(t *testing.T) bool {
	t.Helper()
	at, err := store.ChatPersonTurnAt(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	return at != nil
}
