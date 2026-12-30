// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

var (
	askedAt = time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	// The runs that asked: an automation's that acts as the bot, one that acts
	// as its owner, and one from before questions kept which.
	askedByBot    = threadwake.Asker{AskedAt: askedAt, Identified: true, ActingIdentity: botRun.ActingIdentity, Automation: botRun.Automation}
	askedByOwner  = threadwake.Asker{AskedAt: askedAt, Identified: true}
	askedByUnsaid = threadwake.Asker{AskedAt: askedAt}

	ownersUnattended = runIdentity{Unattended: true}
)

// newAnsweredFixture is the chat of a trigger whose run was started an hour
// before it asked, as the bot, and is now in the given state.
func newAnsweredFixture(t *testing.T, repo *db.TestDB, status db.WorkflowStatus, temporal enums.WorkflowExecutionStatus) waitFixture {
	t.Helper()
	f := newWaitFixtureIn(t, repo, status, temporal)
	seedSelection(t, f.ctx, repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	launchByTrigger(t, f.ctx, repo, f.chatID)
	f.temporal.startedAt = askedAt.Add(-time.Hour)
	f.temporal.lastInputs = map[string]interface{}{v2.InputKeyUnattended: true,
		v2.InputKeyActingIdentity: botRun.ActingIdentity, v2.InputKeyAutomation: botRun.Automation}
	return f
}

// requireNothingWritten checks that a refused answer left the chat as it was.
func (f waitFixture) requireNothingWritten(t *testing.T) {
	t.Helper()
	assert.Empty(t, f.temporal.runsStarted())
	assert.Zero(t, transcriptCount(t, f, continuationAnswer))
	assert.Empty(t, f.mailbox(t))
	assert.Zero(t, f.pause.resetCount())
	chat, err := f.svc.chatForSend(f.ctx, f.chatID, "test-user")
	require.NoError(t, err)
	assert.Nil(t, chat.AdoptedAt, "not taken into the owner's chats")
}

// The run started for an answer acts as the one that asked while nobody
// attends it, however the last run ended.
func TestRunContinuation_ARunStartedForAnAnswerActsAsTheOneThatAsked(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	for _, ended := range []struct {
		name   string
		status db.WorkflowStatus
		in     enums.WorkflowExecutionStatus
		gone   bool
	}{
		{name: "completed", status: db.Completed(), in: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		{name: "cancelled", status: db.Cancelled(), in: enums.WORKFLOW_EXECUTION_STATUS_CANCELED},
		{name: "failed, restarted at its checkpoint", status: db.Failed(), in: enums.WORKFLOW_EXECUTION_STATUS_FAILED},
		{name: "lost", status: db.Active(), gone: true},
	} {
		for _, tc := range []struct {
			name  string
			as    func(context.Context) context.Context
			asker threadwake.Asker
			want  runIdentity
		}{
			{name: "the bot, software answers", as: asSoftware, asker: askedByBot, want: botRun},
			{name: "the bot, the command-line login answers", as: asCLILogin, asker: askedByBot, want: botRun},
			{name: "the bot, the owner answers", as: asPerson, asker: askedByBot},
			{name: "the owner, software answers", as: asSoftware, asker: askedByOwner, want: ownersUnattended},
			{name: "the owner, the owner answers", as: asPerson, asker: askedByOwner},
			{name: "not recorded, software answers", as: asSoftware, asker: askedByUnsaid, want: botRun},
			{name: "not recorded, the owner answers", as: asPerson, asker: askedByUnsaid},
		} {
			t.Run(ended.name+", "+tc.name, func(t *testing.T) {
				f := newAnsweredFixture(t, repo, ended.status, ended.in)
				f.temporal.gone = ended.gone

				_, err := sendAnswerTo(tc.as(f.ctx), f.svc, tc.asker, continuationSend(f.chatID))

				require.NoError(t, err)
				requireIdentity(t, f.temporal.runsStarted(), tc.want)
				if tc.asker.Identified {
					assert.Zero(t, f.temporal.historyReads, "the question says it")
				}
				assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
			})
		}
	}
}

// A chat member's answer to an automation's question leaves its run what it
// was.
func TestRunContinuation_AMembersAnswerKeepsTheIdentity(t *testing.T) {
	testkit.Slow(t, "a chat over pgtest's Postgres")
	f := newCollabFixture(t, core.TriggerEventKindSchedule, db.Completed())
	launchByTrigger(t, context.Background(), f.repo, f.chatID)
	f.deps.Questions = &MockQuestions{PendingQuestionsByThreadFunc: func(context.Context, string) (map[string]*db.Question, error) {
		return nil, nil
	}}

	_, err := sendAnswerTo(f.as(collabReply), f.service(), askedByBot, continuationSend(f.chatID))

	require.NoError(t, err)
	require.Len(t, f.temporal.inputs, 1)
	assert.Equal(t, botRun.ActingIdentity, v2.ActingIdentity(f.temporal.inputs[0].Inputs))
	assert.Equal(t, botRun.Automation, f.temporal.inputs[0].Inputs[v2.InputKeyAutomation])
}

// What a question holds is held to the launcher's rules: only the bot is
// anything but the owner.
func TestRunContinuation_AnUnknownIdentityIsTheOwners(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := newAnsweredFixture(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)

	_, err := sendAnswerTo(asSoftware(f.ctx), f.svc, threadwake.Asker{AskedAt: askedAt, Identified: true, ActingIdentity: "root", Automation: "nightly"}, continuationSend(f.chatID))

	require.NoError(t, err)
	requireIdentity(t, f.temporal.runsStarted(), ownersUnattended)
}

// A failed run whose history is replayed goes on with the inputs it recorded,
// whoever answers: the send changes neither who it acts as nor that nobody
// attends it.
func TestRunContinuation_AReplayedRunIsHandedNoIdentity(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	for name, as := range map[string]func(context.Context) context.Context{"software": asSoftware, "the owner": asPerson} {
		f := newAnsweredFixture(t, repo, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
		f.pause.replays = true

		_, err := sendAnswerTo(as(f.ctx), f.svc, askedByBot, continuationSend(f.chatID))

		require.NoError(t, err)
		assert.Empty(t, f.temporal.runsStarted())
		require.Len(t, f.pause.updates, 1)
		for _, key := range []string{v2.InputKeyActingIdentity, v2.InputKeyAutomation, v2.InputKeyUnattended} {
			assert.NotContains(t, f.pause.updates[0], key, name)
		}
	}
}

// The question does not say who asked, and the chat's last run cannot be shown
// to be the one that did: no run starts as somebody else. The answer is
// refused, for good or for now, before anything is written.
func TestRunContinuation_NoRunStartsForAnUnknownAsker(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	for _, ended := range []struct {
		name   string
		status db.WorkflowStatus
		in     enums.WorkflowExecutionStatus
		gone   bool
	}{
		{name: "completed", status: db.Completed(), in: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		{name: "failed", status: db.Failed(), in: enums.WORKFLOW_EXECUTION_STATUS_FAILED},
		{name: "lost", status: db.Active(), gone: true},
	} {
		for _, tc := range []struct {
			name string
			make func(*endedRunTemporalClient)
			code connect.Code
		}{
			{"the history is gone", func(c *endedRunTemporalClient) { c.historyErr = serviceerror.NewNotFound("gone") }, connect.CodeFailedPrecondition},
			{"a run in between", func(c *endedRunTemporalClient) { c.startedAt = askedAt.Add(time.Minute) }, connect.CodeFailedPrecondition},
			{"a run as it was asked", func(c *endedRunTemporalClient) { c.startedAt = askedAt }, connect.CodeFailedPrecondition},
			{"the start has no time", func(c *endedRunTemporalClient) { c.startedAt = time.Time{} }, connect.CodeFailedPrecondition},
			{"unreadable now", func(c *endedRunTemporalClient) { c.historyErr = assert.AnError }, connect.CodeUnavailable},
		} {
			t.Run(ended.name+", "+tc.name, func(t *testing.T) {
				f := newAnsweredFixture(t, repo, ended.status, ended.in)
				f.temporal.gone = ended.gone
				tc.make(f.temporal.endedRunTemporalClient)
				req := continuationSend(f.chatID)

				_, err := sendAnswerTo(asSoftware(f.ctx), f.svc, askedByUnsaid, req)

				require.Error(t, err)
				assert.Equal(t, tc.code, svcerr.Code(err))
				for _, private := range []string{"bot", "identity", "owner", botRun.Automation, "test-user"} {
					assert.NotContains(t, err.Error(), private)
				}
				f.requireNothingWritten(t)

				_, err = sendAnswerTo(asPerson(f.ctx), f.svc, askedByUnsaid, req)
				require.NoError(t, err, "the owner answers as themselves")
				requireIdentity(t, f.temporal.runsStarted(), runIdentity{})
			})
		}
	}
}

// An open run acts on the answer as itself, whatever the question says of it.
func TestRunContinuation_AnOpenRunTakesAnAnswerFromAnUnknownAsker(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	for _, status := range []db.WorkflowStatus{db.Active(), db.Completed()} {
		f := newAnsweredFixture(t, repo, status, enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		f.temporal.historyErr = serviceerror.NewNotFound("gone")

		_, err := sendAnswerTo(asSoftware(f.ctx), f.svc, askedByUnsaid, continuationSend(f.chatID))

		require.NoError(t, err)
		assert.Len(t, f.temporal.threadWakes(), 1)
		assert.Len(t, f.mailbox(t), 1)
		assert.Empty(t, f.temporal.runsStarted())
	}
}

// The run closes as it is told of the answer, which is written by then. If who
// asked is not known for good the answer stays, no run starts and the chat is
// told once; if only for now, the send fails and is made again.
func TestRunContinuation_TheRunClosesUnderAnAnswerFromAnUnknownAsker(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	closing := func(t *testing.T) (waitFixture, func(*memoryReceipt, *connect.Request[reliantv1.SendMessageRequest]) error) {
		f := newAnsweredFixture(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		withFlakyTemporal(f).closeOnWake = true
		return f, func(receipt *memoryReceipt, req *connect.Request[reliantv1.SendMessageRequest]) error {
			_, err := sendAnswerTo(threadwake.WithAnswerReceipt(asSoftware(f.ctx), receipt), f.svc, askedByUnsaid, req)
			return err
		}
	}
	notes := func(t *testing.T, f waitFixture) int {
		t.Helper()
		return transcriptCount(t, f, identityGoneNote)
	}

	t.Run("for good", func(t *testing.T) {
		f, send := closing(t)
		f.temporal.historyErr = serviceerror.NewNotFound("gone")
		req, receipt := continuationSend(f.chatID), &memoryReceipt{}
		for range 2 {
			require.NoError(t, send(receipt, req))
			assert.Empty(t, f.temporal.runsStarted())
			assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
			assert.Equal(t, 1, notes(t, f))
		}
	})
	t.Run("for now", func(t *testing.T) {
		f, send := closing(t)
		f.temporal.historyErr = assert.AnError
		req, receipt := continuationSend(f.chatID), &memoryReceipt{}
		err := send(receipt, req)
		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
		assert.Empty(t, f.temporal.runsStarted())
		assert.Zero(t, notes(t, f))

		f.temporal.historyErr = nil
		require.NoError(t, send(receipt, req))
		requireIdentity(t, f.temporal.runsStarted(), botRun)
		assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	})
	t.Run("for now, then the run is lost", func(t *testing.T) {
		f, send := closing(t)
		f.temporal.historyErr = assert.AnError
		req, receipt := continuationSend(f.chatID), &memoryReceipt{}
		require.Error(t, send(receipt, req))

		f.temporal.gone, f.temporal.historyErr = true, serviceerror.NewNotFound("gone")
		require.NoError(t, send(receipt, req))
		assert.Empty(t, f.temporal.runsStarted())
		assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
		assert.Equal(t, 1, notes(t, f))
	})
	t.Run("the asking run", func(t *testing.T) {
		f, send := closing(t)
		require.NoError(t, send(&memoryReceipt{}, continuationSend(f.chatID)))
		requireIdentity(t, f.temporal.runsStarted(), botRun)
	})
}
