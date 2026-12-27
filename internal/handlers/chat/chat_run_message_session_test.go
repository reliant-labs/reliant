// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
)

func (c *waitTemporalClient) forgetWakes() {
	c.wakeMu.Lock()
	defer c.wakeMu.Unlock()
	c.wakes = nil
}

// launchedBy makes f's chat one an event of kind launched; parent is the chat
// whose run started it, for agent.start_run.
func (f waitFixture) launchedBy(t *testing.T, kind core.TriggerEventKind, parent string) {
	t.Helper()
	created, err := rowreads.Of(f.repo).CreateTriggerEvent(f.ctx, &core.TriggerEvent{
		ID: uuid.NewString(), UserID: "test-user", Kind: kind, DedupeKey: f.chatID, OccurredAt: time.Now(),
		Payload: map[string]any{"parent_chat_id": parent}, Outcome: core.TriggerEventLaunched, ChatID: &f.chatID, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.True(t, created)
}

// Another run's message, or the resume it asks for, hands a run the owner's
// session only in a chat the owner is behind, and wakes its machine only then.
// The owner, in person, hands it everywhere.
func TestHandedSession_AnotherRunHandsItOnlyWhereTheOwnerIsBehindTheChat(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	holdOwnersSession(t)
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	const running = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	sender := newWaitFixtureIn(t, repo, db.Active(), running)
	ownerWrites := func(t *testing.T, f waitFixture) {
		t.Helper()
		require.NoError(t, rowreads.Of(repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
	}
	startedFrom := func(t *testing.T, f waitFixture, kind core.TriggerEventKind) waitFixture {
		t.Helper()
		parent := newWaitFixtureIn(t, repo, db.Active(), running)
		parent.launchedBy(t, kind, "")
		f.launchedBy(t, core.TriggerEventKindAgentStartRun, parent.chatID)
		return parent
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f waitFixture)
		hands bool
	}{
		{name: "a person's chat", setup: func(t *testing.T, f waitFixture) { f.launchedBy(t, core.TriggerEventKindChatStart, "") }, hands: true},
		{name: "a chat without a launch", setup: func(*testing.T, waitFixture) {}, hands: true},
		{name: "a command-line chat", setup: func(t *testing.T, f waitFixture) { f.launchedBy(t, core.TriggerEventKindCLIRun, "") }},
		{name: "a command-line chat the owner wrote in", setup: func(t *testing.T, f waitFixture) {
			f.launchedBy(t, core.TriggerEventKindCLIRun, "")
			ownerWrites(t, f)
		}, hands: true},
		{name: "a trigger's chat", setup: func(t *testing.T, f waitFixture) { f.launchedBy(t, core.TriggerEventKindSchedule, "") }},
		{name: "a trigger's chat the owner wrote in", setup: func(t *testing.T, f waitFixture) {
			f.launchedBy(t, core.TriggerEventKindSchedule, "")
			ownerWrites(t, f)
		}},
		{name: "one a person's run started", setup: func(t *testing.T, f waitFixture) { startedFrom(t, f, core.TriggerEventKindChatStart) }, hands: true},
		{name: "one a command-line run started", setup: func(t *testing.T, f waitFixture) { startedFrom(t, f, core.TriggerEventKindCLIRun) }},
		{name: "one a trigger's run started, the owner wrote in the trigger's", setup: func(t *testing.T, f waitFixture) {
			ownerWrites(t, startedFrom(t, f, core.TriggerEventKindSchedule))
		}},
		{name: "one a trigger's run started, the owner wrote in it", setup: func(t *testing.T, f waitFixture) {
			startedFrom(t, f, core.TriggerEventKindSchedule)
			ownerWrites(t, f)
		}, hands: true},
		{name: "one started through the API", setup: func(t *testing.T, f waitFixture) { f.launchedBy(t, core.TriggerEventKindAgentStartRun, "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := map[bool]string{true: heldSession}[tc.hands]

			f := newWaitFixtureIn(t, repo, db.Active(), running)
			tc.setup(t, f)
			router := &wakeRecordingRouter{Recorder: &toolexectest.Recorder{}}
			f.svc.deps.Router = router
			sendsMessage(t, asRunOf(sender)(f.ctx), f)
			assert.Equal(t, want, handedByDoorbell(t, f).session, "the message")
			assert.Len(t, router.jwts, map[bool]int{true: 1}[tc.hands], "wakes of the machine")

			f.temporal.forgetWakes()
			sendsMessage(t, asPerson(f.ctx), f)
			assert.Equal(t, heldSession, handedByDoorbell(t, f).session, "the owner's own")

			f = newWaitFixtureIn(t, repo, db.Paused(), running)
			tc.setup(t, f)
			pressesResume(t, capacitywake.WithResumeByRun(f.ctx), f)
			assert.Equal(t, want, handedByResume(t, f).session, "the resume")
			assert.Equal(t, want, handedByCapacityWake(t, f).session, "the wake after it")
		})
	}
}

// The owner's message in a command-line chat is what puts them behind it.
func TestHandedSession_AnotherRunHandsItInACommandLineChatOnceTheOwnerWrites(t *testing.T) {
	holdOwnersSession(t)
	sender := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	f := newWaitFixtureIn(t, sender.repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	f.launchedBy(t, core.TriggerEventKindCLIRun, "")

	for _, step := range []struct {
		as   func(context.Context) context.Context
		want string
	}{{asRunOf(sender), ""}, {asCLILogin, heldSession}, {asRunOf(sender), ""}, {asPerson, heldSession}, {asRunOf(sender), heldSession}} {
		f.temporal.forgetWakes()
		sendsMessage(t, step.as(f.ctx), f)
		assert.Equal(t, step.want, handedByDoorbell(t, f).session)
	}
}

// The CLI login's message still wakes the machine, as it did: it may be the
// only thing that can, for a run started through the API.
func TestSendMessage_TheCLILoginStillWakesTheMachine(t *testing.T) {
	holdOwnersSession(t)
	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	f.startedThroughTheAPI(t)
	router := &wakeRecordingRouter{Recorder: &toolexectest.Recorder{}}
	f.svc.deps.Router = router

	sendsMessage(t, asCLILogin(f.ctx), f)

	assert.Len(t, router.jwts, 1)
	assert.Empty(t, handedByDoorbell(t, f).session)
}
