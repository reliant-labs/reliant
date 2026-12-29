// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// heldSession is the session the process holds for the owner because of some
// other run or request of theirs. The tests that set it are not parallel: it is
// the process's, and every fixture here has the same owner.
const heldSession = "held-by-the-process"

func holdOwnersSession(t *testing.T) {
	t.Helper()
	auth.SetUserJWT("test-user", heldSession)
	t.Cleanup(func() { auth.SetUserJWT("test-user", "") })
}

// requireRestarted asserts the one run started, and whose it is: a person's,
// with their session, or an automation's, unattended and with none.
func requireRestarted(t *testing.T, started []startedRun, persons bool) {
	t.Helper()
	require.Len(t, started, 1)
	assert.Equal(t, !persons, v2.IsUnattended(started[0].input.Inputs), "unattended")
	want := ""
	if persons {
		want = heldSession
	}
	assert.Equal(t, want, started[0].input.ExecContext.UserJWT, "session")
}

// A run started for a message that was left waiting is the chat's: a person's
// chat goes on with their session, an automation's without one and unattended,
// whatever the message is and whatever brought it back.
func TestContinueQueued_TheChatDecidesWhoseRunItIs(t *testing.T) {
	holdOwnersSession(t)
	byTrigger := func(t *testing.T, f continueFixture) { launchByTrigger(t, f.ctx, f.repo, f.chatID) }
	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T, f continueFixture)
		persons bool
	}{
		{
			name:    "a person's message that waited for its machine",
			setup:   func(t *testing.T, f continueFixture) { f.queueForMachine(t) },
			persons: true,
		},
		{name: "a trigger's own start message", setup: byTrigger},
		{
			name: "another run's message in a trigger's chat",
			setup: func(t *testing.T, f continueFixture) {
				byTrigger(t, f)
				require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
					ID: uuid.NewString(), FromThreadID: f.threadID, ChatID: f.chatID, ToThreadID: f.threadID,
					Kind: core.AgentMessageKindRunMessage, Subject: "status", Body: "done?", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
				}))
			},
		},
		{
			name: "a trigger's chat its owner has written in",
			setup: func(t *testing.T, f continueFixture) {
				byTrigger(t, f)
				require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
			},
			persons: true,
		},
		{
			// Its own preflight queues it: only a trigger's own run is told
			// apart there.
			name: "a run a trigger's run started, that waited for its machine",
			setup: func(t *testing.T, f continueFixture) {
				_, parent := setupAbsorbFixture(t, f.repo, "test-user", db.Completed())
				launchByTrigger(t, f.ctx, f.repo, parent.chatID)
				created, err := rowreads.Of(f.repo).CreateTriggerEvent(f.ctx, &core.TriggerEvent{
					ID: uuid.NewString(), UserID: "test-user", Kind: core.TriggerEventKindAgentStartRun, DedupeKey: f.chatID,
					OccurredAt: time.Now(), Payload: map[string]any{"parent_chat_id": parent.chatID},
					Outcome: core.TriggerEventLaunched, ChatID: &f.chatID, CreatedAt: time.Now(),
				})
				require.NoError(t, err)
				require.True(t, created)
				f.queueForMachine(t)
			},
		},
		{
			name: "a trigger's chat whose attendance cannot be read",
			setup: func(t *testing.T, f continueFixture) {
				byTrigger(t, f)
				require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
				client := f.repo.ORM()
				f.svc.deps.Attendance = handlers.Attendance{Store: unreadablePersonTurns{attendanceRows{client}}, Triggers: handlers.NewTriggerReads(client)}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinueFixture(t, false)
			tc.setup(t, f)

			started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

			require.NoError(t, err)
			require.True(t, started)
			requireRestarted(t, f.temporal.runsStarted(), tc.persons)
		})
	}
}

// unreadablePersonTurns cannot say whether a person took a turn in a chat.
type unreadablePersonTurns struct{ attendanceRows }

func (unreadablePersonTurns) ChatPersonTurnAt(context.Context, string) (*time.Time, error) {
	return nil, errors.New("db down")
}

// A run started for a wait's result is unattended, without a session, when an
// unattended run registered the wait or the chat is an automation's; a
// person's own wait goes on with theirs.
func TestWaitResult_TheRunIsWhoseTheWaitOrChatWas(t *testing.T) {
	holdOwnersSession(t)
	for _, tc := range []struct {
		name      string
		recorded  runIdentity
		triggered bool
		persons   bool
	}{
		{name: "a person's wait", persons: true},
		{name: "an automation's wait", recorded: botRun},
		{name: "a wait recorded as attended in an automation's chat", triggered: true},
	} {
		t.Run(tc.name+", after a completed run", func(t *testing.T) {
			f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			if tc.triggered {
				launchByTrigger(t, f.ctx, f.repo, f.chatID)
			}
			w := f.resolvedWait(t, tc.recorded)

			delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

			require.NoError(t, err)
			require.Equal(t, WaitStartedRun, delivery)
			requireRestarted(t, f.temporal.runsStarted(), tc.persons)
		})
		t.Run(tc.name+", after a failed run", func(t *testing.T) {
			f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
			if tc.triggered {
				launchByTrigger(t, f.ctx, f.repo, f.chatID)
			}
			queueWaitResultRow(t, f, f.resolvedWait(t, tc.recorded))

			started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

			require.NoError(t, err)
			require.True(t, started)
			requireRestarted(t, f.temporal.runsStarted(), tc.persons)
		})
	}
}

// Whether a person spoke since an automation's wait cannot be read: no run is
// started as anybody. The wait stays resolved, and the retry delivers it.
func TestDeliverWaitResult_UnreadablePersonTurnIsRetried(t *testing.T) {
	t.Parallel()

	for _, root := range []struct {
		name   string
		status enums.WorkflowExecutionStatus
	}{{"a closed run", enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}, {"a run about to end", enums.WORKFLOW_EXECUTION_STATUS_RUNNING}} {
		t.Run(root.name, func(t *testing.T) {
			t.Parallel()

			f := newWaitFixture(t, db.Completed(), root.status)
			w := f.resolvedWait(t, botRun)
			turns := f.svc.deps.PersonTurns
			f.svc.deps.PersonTurns = unreadablePersonTurns{}

			_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

			require.Error(t, err)
			assert.Empty(t, f.temporal.runsStarted())
			assert.Empty(t, f.temporal.threadWakes())
			assert.Equal(t, core.WaitResolved, f.wait(t, w.ID).State)

			f.svc.deps.PersonTurns = turns
			_, err = f.svc.DeliverWaitResult(f.ctx, w.ID)
			require.NoError(t, err)
			assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
			assert.Len(t, f.mailbox(t), 1, "the result is queued once")
		})
	}
}

// The same read failing for a chat queued for its machine starts nothing and
// leaves it queued for the next sweep.
func TestContinueQueued_UnreadablePersonTurnStaysQueued(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	queueWaitResultRow(t, f, f.resolvedWait(t, botRun))
	_, err := rowreads.WithRepo(f.repo).SetChatQueuedForMachine(f.ctx, f.chatID, true)
	require.NoError(t, err)
	turns := f.svc.deps.PersonTurns
	f.svc.deps.PersonTurns = unreadablePersonTurns{}

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.Error(t, err)
	assert.False(t, started)
	assert.Empty(t, f.temporal.runsStarted())
	queued, err := store.ListChatsQueuedForMachine(f.ctx, f.repo.ORM(), "test-user", 10)
	require.NoError(t, err)
	require.Len(t, queued, 1)

	f.svc.deps.PersonTurns = turns
	started, err = f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.True(t, started)
}
