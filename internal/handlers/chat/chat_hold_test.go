// Copyright (c) 2027 Reliant Labs
package chat

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// holdChat holds chatID for reason; ended says that it no longer applies.
func holdChat(t *testing.T, repo *db.TestDB, chatID, reason string, ended bool) {
	t.Helper()
	_, err := repo.ORM().Exec(context.Background(), `
INSERT INTO chat_holds (chat_id, reason, ended_at) VALUES ($1, $2, CASE WHEN $3::boolean THEN now() END)
ON CONFLICT (chat_id, reason) DO UPDATE SET ended_at = EXCLUDED.ended_at`, chatID, reason, ended)
	require.NoError(t, err)
}

func holdsOf(t *testing.T, repo *db.TestDB, chatID string) int {
	t.Helper()
	holds, err := store.ListChatHolds(context.Background(), repo.ORM(), chatID)
	require.NoError(t, err)
	return len(holds)
}

func requireHeld(t *testing.T, err error, contains string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	reason, _ := svcerr.ReasonOf(err)
	require.Equal(t, errreason.ChatHeld, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader), "reason %q of %v", reason, err)
	require.Contains(t, svcerr.ToConnect(err).Message(), contains)
}

// unreadableHolds is the workflow reader when the holds cannot be read.
type unreadableHolds struct{ launch.WorkflowLoader }

func (unreadableHolds) ListChatHolds(context.Context, string) ([]core.ChatHold, error) {
	return nil, errors.New("connection reset")
}

// Nothing a person, a machine or the server does starts or continues a run of a
// held chat, and a refused request leaves nothing behind. That holds while the
// reason lasts, and after it for everything but the owner going on.
func TestHeldChat_NothingStartsOrIsWritten(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	helper := threadWithWindow(t, f.ctx, f.repo, f.chatID, "helper")
	holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, false)
	_, err := store.SetChatQueuedForMachine(f.ctx, f.repo.ORM(), f.chatID, true)
	require.NoError(t, err)
	before := f.written()
	const why = "its organization is suspended"

	requireHeld(t, f.send("to the chat"), why)
	requireHeld(t, f.sendToThread(f.thread, "to the main thread"), why)
	requireHeld(t, f.sendToThread(helper, "to a sub-agent"), why)
	_, err = f.svc.ResumeChat(f.ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: f.chatID}))
	requireHeld(t, err, why)
	_, err = f.compact("")
	requireHeld(t, err, why)
	_, err = f.svc.startChatRun(f.ctx, f.svc.newRunOptions(f.chatID), v2.WorkflowInput{ChatID: f.chatID, WorkflowName: "builtin://agent", ExecContext: &v2.ExecutionContext{Thread: f.thread}})
	requireHeld(t, err, why)
	for _, unasked := range []func(context.Context, string) (bool, error){f.svc.ContinueQueued, f.svc.ResumePausedForMachine} {
		started, err := unasked(f.ctx, f.chatID)
		require.NoError(t, err, "nobody asked, so a held chat is no failure")
		assert.False(t, started)
	}

	assert.Equal(t, before, f.written(), "a refused message is written nowhere")
	assert.Empty(t, f.temporal.starts())
	var compactions int
	require.NoError(t, f.repo.ORM().QueryRow(f.ctx, `SELECT count(*) FROM workflows WHERE id = $1`, f.id).Scan(&compactions))
	assert.Zero(t, compactions, "no compaction is recorded")
	var waiting bool
	require.NoError(t, f.repo.ORM().QueryRow(f.ctx, `SELECT queued_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, f.chatID).Scan(&waiting))
	assert.True(t, waiting, "a message that waits for the machine still does")
}

// What cannot be read is refused too, as something to try again and never as a
// hold; nobody's run is started or ended over it.
func TestHeldChat_UnreadableStartsNothing(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	f.svc.deps.Workflows = unreadableHolds{f.svc.deps.Workflows}
	before := f.written()

	_, resumeErr := f.svc.ResumeChat(f.ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: f.chatID}))
	_, compactErr := f.compact("")
	_, continueErr := f.svc.ContinueQueued(f.ctx, f.chatID)
	_, machineErr := f.svc.ResumePausedForMachine(f.ctx, f.chatID)
	for name, err := range map[string]error{
		"send": f.send("hello"), "send to a thread": f.sendToThread(f.thread, "hello"), "resume": resumeErr,
		"compact": compactErr, "continue a queued message": continueErr, "machine is back": machineErr,
	} {
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), name)
		assert.False(t, chathold.Held(err), name)
	}
	assert.Equal(t, before, f.written())
	assert.Empty(t, f.temporal.starts())
	assert.Equal(t, db.Completed(), f.row(f.chatID).Status, "the chat's run keeps its state")
}

// Of two reasons one ends: the chat stays held and the text names the other.
// Once both have ended nothing starts by itself. The owner's message does it,
// and releases the chat.
func TestHeldChat_OwnerContinuesOnceEveryReasonHasEnded(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, false)
	holdChat(t, f.repo, f.chatID, core.ChatHoldProjectDeleted, true)
	err := f.send("go on")
	requireHeld(t, err, "its organization is suspended")
	require.NotContains(t, err.Error(), "deletion")

	holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, true)
	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.False(t, started)
	_, err = f.compact("")
	requireHeld(t, err, "stays paused until its owner")
	assert.Empty(t, f.temporal.starts())
	assert.Equal(t, 2, holdsOf(t, f.repo, f.chatID))

	require.NoError(t, f.send("go on"))
	assert.Equal(t, []string{f.chatID}, f.temporal.starts())
	assert.Zero(t, holdsOf(t, f.repo, f.chatID))
}

// Each way the owner goes on releases a chat whose reasons have ended. Neither
// another run, nor an answer sent on to the chat, nor a credential a machine
// holds does.
func TestHeldChat_WhoMayContinue(t *testing.T) {
	t.Parallel()
	chat := &db.Chat{ID: "chat", UserID: "owner"}
	ctx := auth.WithCredential(context.Background(), auth.CredentialSession)
	assert.True(t, continuesAsOwner(ctx, chat, "owner"))
	assert.False(t, continuesAsOwner(ctx, chat, "member"))
	assert.False(t, continuesAsOwner(db.WithMessageOrigin(ctx, db.MessageOrigin{ThreadID: "other"}), chat, "owner"), "another run's message")
	assert.False(t, continuesAsOwner(threadwake.WithRunContinuation(ctx, threadwake.Asker{}), chat, "owner"), "an answer sent on")

	for name, goOn := range map[string]func(*compactionFixture) error{
		"SendAgentMessage": func(f *compactionFixture) error { return f.sendToThread(f.thread, "go on") },
		"ResumeChat": func(f *compactionFixture) error {
			_, err := f.svc.ResumeChat(f.ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: f.chatID}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCompactionFixture(t)
			holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, true)
			require.NoError(t, goOn(f))
			assert.Zero(t, holdsOf(t, f.repo, f.chatID))
		})
	}
}

// A resolved wait stays owed while its chat is held: nothing is queued, and its
// retry delivers it afterwards.
func TestHeldChat_WaitResultStaysOwed(t *testing.T) {
	t.Parallel()
	for name, ended := range map[string]bool{"held": false, "ended": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			w := f.resolvedWait(t, botRun)
			holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, ended)

			_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

			require.Error(t, err)
			assert.True(t, chathold.Held(err))
			assert.Equal(t, core.WaitResolved, f.wait(t, w.ID).State)
			assert.Empty(t, f.mailbox(t))
			assert.Empty(t, f.temporal.runsStarted())
		})
	}
}

// A chat the breaker paused for its machine is not resumed while it is held,
// and its mark stays for when it no longer is.
func TestHeldChat_MachineBackResumesNothing(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	f.markBreakerPause(t)
	holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, false)

	resumed, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.False(t, resumed)
	assert.Zero(t, f.pause.resumeCount())
	assert.Zero(t, f.systemNotes(t))
	assert.False(t, f.isMarked(t), "the sweep's list leaves a held chat out")
	_, err = f.repo.ORM().Exec(f.ctx, `DELETE FROM chat_holds WHERE chat_id = $1`, f.chatID)
	require.NoError(t, err)
	assert.True(t, f.isMarked(t))
}

// Steps that queue a message or resume for one ask for themselves: a hold can
// begin after the caller's own check. A message already queued is withdrawn.
func TestHeldChat_HeldAfterTheFirstCheck(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	queue := func(id string) *db.AgentMessage {
		return &db.AgentMessage{ID: id, ChatID: f.chatID, FromThreadID: f.thread, ToThreadID: f.thread, Kind: core.AgentMessageKindHumanMessage, Status: core.AgentMessageStatusQueued, Body: id}
	}
	for _, id := range []string{"resumes", "starts"} {
		_, _, err = f.svc.enqueueHumanMessage(f.ctx, queue(id), true)
		require.NoError(t, err)
	}
	holdChat(t, f.repo, f.chatID, core.ChatHoldOrgSuspended, false)
	before := f.written()

	_, _, err = f.svc.queueThreadMessage(f.ctx, chat, "test-user", false, queue("late"), true, func() { t.Error("the thread is revived for a refused message") })
	requireHeld(t, err, "suspended")
	assert.Equal(t, before, f.written())
	_, err = f.svc.resumePausedRunForMessage(f.ctx, "test-user", chat, f.thread, "resumes")
	requireHeld(t, err, "suspended")
	_, err = f.svc.startRunForQueuedRow(f.ctx, chat, f.thread, "starts")
	requireHeld(t, err, "suspended")
	queued, err := store.NewAgentMessageExtStore(f.repo.ORM()).ListQueuedAgentMessagesForThread(f.ctx, f.thread)
	require.NoError(t, err)
	assert.Empty(t, queued, "withdrawn, as the sender was told no")
	assert.Empty(t, f.temporal.starts())
}

// A run is not started to resume a stopped sub-agent of a held chat. The sender
// reads why, and the message queued for it is withdrawn.
func TestHeldChat_StoppedSubAgentIsNotResumed(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	stopSubAgent(t, repo, ctx, fx, db.ThreadStatusFailed, db.Failed())
	stoppedSpawnRun(t, repo, ctx, fx, "tc-stopped")
	require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.rootThreadID, db.Completed()))
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	chat.WorkflowName = ptr.Of("builtin://agent")
	require.NoError(t, rowreads.Of(repo).UpdateChat(ctx, chat))
	seedSelection(t, ctx, repo, fx.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal := &closingRunTemporalClient{closed: true}
	svc := lateMessageService(repo, temporal)
	_, _, err = svc.enqueueHumanMessage(ctx, &db.AgentMessage{ID: "queued", ChatID: fx.chatID, FromThreadID: fx.rootThreadID, ToThreadID: fx.childThreadID,
		Kind: core.AgentMessageKindHumanMessage, Status: core.AgentMessageStatusQueued, Body: "carry on"}, true)
	require.NoError(t, err)
	holdChat(t, repo, fx.chatID, core.ChatHoldOrgSuspended, false)

	_, err = svc.startRunResumingStoppedAgent(ctx, "test-user", chat, fx.childThreadID, "queued")

	requireHeld(t, err, "its organization is suspended")
	assert.Empty(t, temporal.runsStarted())
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued)
}

// The conversation of a held chat goes on in no other chat, whatever the
// reason, ended or not. Nothing is written to the source.
func TestHeldChat_IsNotCopied(t *testing.T) {
	e := newBranchContinueEnv(t)
	messageID := e.lastMessageID(t)
	chats := func() (n int) {
		require.NoError(t, e.repo.ORM().QueryRow(e.ctx, `SELECT count(*) FROM chats`).Scan(&n))
		return n
	}
	before := chats()
	branch := func(noMachine bool) error {
		_, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: e.sourceID, MessageId: messageID, NoMachine: ptr.Of(noMachine)}))
		return err
	}
	for _, reason := range []string{core.ChatHoldProjectDeleted, core.ChatHoldOrgSuspended, "some_later_reason"} {
		for _, ended := range []bool{false, true} {
			holdChat(t, e.repo, e.sourceID, reason, ended)
			requireHeld(t, branch(false), "can't be branched")
			requireHeld(t, branch(true), "can't be branched")
		}
		_, err := e.repo.ORM().Exec(e.ctx, `DELETE FROM chat_holds`)
		require.NoError(t, err)
	}
	assert.Equal(t, before, chats())
	require.NoError(t, branch(false))

	c := newContinueAuthorsEnv(t)
	holdChat(t, c.repo, c.sourceID, core.ChatHoldOrgSuspended, false)
	id := uuid.NewString()
	_, err := c.svc.ContinueChatInProject(c.ctx, connect.NewRequest(&reliantv1.ContinueChatInProjectRequest{ChatId: c.sourceID, ProjectId: c.destination, ContinuationId: &id}))
	requireHeld(t, err, "can't be continued in another project")
}

// A held branch that has not started yet is not started by its first message,
// until its owner sends it once every reason has ended.
func TestHeldChat_PendingBranchIsNotStarted(t *testing.T) {
	e := newBranchContinueEnv(t)
	resp, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: e.sourceID, MessageId: e.lastMessageID(t)}))
	require.NoError(t, err)
	branchID := resp.Msg.GetChat().GetId()
	start := func() error {
		_, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.ChatId = &branchID })
		return err
	}
	holdChat(t, e.repo, branchID, core.ChatHoldOrgSuspended, false)
	requireHeld(t, start(), "suspended")
	assert.Empty(t, e.temporal.runsFor(branchID))

	holdChat(t, e.repo, branchID, core.ChatHoldOrgSuspended, true)
	require.NoError(t, start())
	assert.Len(t, e.temporal.runsFor(branchID), 1)
	assert.Zero(t, holdsOf(t, e.repo, branchID))
}

// Starting a branch ends its hold under the chat's lock, so it waits for
// whoever is about to hold or pause it.
func TestHeldChat_StartWaitsForTheChatsLock(t *testing.T) {
	t.Parallel()
	e := newBranchContinueEnv(t)
	resp, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: e.sourceID, MessageId: e.lastMessageID(t)}))
	require.NoError(t, err)
	branchID := resp.Msg.GetChat().GetId()
	holdChat(t, e.repo, branchID, core.ChatHoldProjectDeleted, true)

	release, err := store.LockChatRunControl(e.ctx, e.repo.ORM(), branchID)
	require.NoError(t, err)
	defer release()
	started := make(chan error, 1)
	go func() {
		_, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.ChatId = &branchID })
		started <- err
	}()
	testkit.Eventually(t, "the start to wait for the lock", func() bool {
		var waiting int
		err := e.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'advisory'`).Scan(context.Background(), &waiting)
		return err == nil && waiting > 0
	})
	assert.Equal(t, 1, holdsOf(t, e.repo, branchID), "nothing is settled without the lock")
	release()
	require.NoError(t, <-started)
	assert.Zero(t, holdsOf(t, e.repo, branchID))
	assert.Len(t, e.temporal.runsFor(branchID), 1)
}
