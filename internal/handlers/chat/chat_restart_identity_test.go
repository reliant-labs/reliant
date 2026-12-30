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
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/claimcheck"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// endedRunSession is the session an ended run was started with. No run started
// after it may get it.
const endedRunSession = "session-of-the-ended-run"

// GetWorkflowHistory serves the ended run's start event: lastInputs and the
// session it held, or historyErr.
func (c *endedRunTemporalClient) GetWorkflowHistory(context.Context, string, string, bool, enums.HistoryEventFilterType) client.HistoryEventIterator {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.historyReads++
	if c.historyErr != nil {
		return failedHistory{c.historyErr}
	}
	input := c.startInput
	if input == nil {
		var err error
		if input, err = rtemporal.NewFlexibleDataConverter().ToPayloads(v2.WorkflowInput{
			Inputs: c.lastInputs, ExecContext: &v2.ExecutionContext{UserJWT: endedRunSession},
		}); err != nil {
			return failedHistory{err}
		}
	}
	var at *timestamppb.Timestamp
	if !c.startedAt.IsZero() {
		at = timestamppb.New(c.startedAt)
	}
	return &closeEventIterator{event: &historypb.HistoryEvent{
		EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		EventTime: at,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{Input: input},
		},
	}}
}

type failedHistory struct{ err error }

func (failedHistory) HasNext() bool                            { return true }
func (h failedHistory) Next() (*historypb.HistoryEvent, error) { return nil, h.err }

// newBotRunFixture is the chat of a trigger whose run acted as the bot and
// ended after it had replied: nothing is owed until a test adds it.
func newBotRunFixture(t *testing.T, replays bool) continueFixture {
	t.Helper()
	f := newContinueFixture(t, replays)
	launchByTrigger(t, f.ctx, f.repo, f.chatID)
	f.temporal.lastInputs[v2.InputKeyUnattended] = true
	f.temporal.lastInputs[v2.InputKeyActingIdentity] = botRun.ActingIdentity
	f.temporal.lastInputs[v2.InputKeyAutomation] = botRun.Automation
	f.reply(t)
	return f
}

func (f continueFixture) reply(t *testing.T) {
	t.Helper()
	_, err := messagewrite.Over(f.repo).SaveMessageToThread(f.ctx, f.chatID, f.threadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT),
		"working on it", &f.threadID, nil, nil)
	require.NoError(t, err)
}

func (f continueFixture) queueMail(t *testing.T, kind core.AgentMessageKind) string {
	t.Helper()
	m := &db.AgentMessage{ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
		Kind: kind, Body: "body", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now()}
	switch kind {
	case core.AgentMessageKindCompletion, core.AgentMessageKindCancelled, core.AgentMessageKindFailed:
		call := uuid.NewString()
		m.ToolCallID = &call
	}
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), m))
	return m.ID
}

func (f continueFixture) ownerWrites(t *testing.T) {
	t.Helper()
	require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
}

func (f continueFixture) queuedForMachine(t *testing.T) bool {
	t.Helper()
	queued, err := store.ListChatsQueuedForMachine(f.ctx, f.repo.ORM(), "test-user", 10)
	require.NoError(t, err)
	return len(queued) > 0
}

func requireIdentity(t *testing.T, started []startedRun, want runIdentity) {
	t.Helper()
	require.Len(t, started, 1)
	inputs := started[0].input.Inputs
	automation, _ := inputs[v2.InputKeyAutomation].(string)
	assert.Equal(t, want, runIdentity{ActingIdentity: v2.ActingIdentity(inputs), Automation: automation, Unattended: v2.IsUnattended(inputs)})
	assert.NotEqual(t, endedRunSession, started[0].input.ExecContext.UserJWT, "the ended run's session is not carried over")
	if want.Unattended {
		assert.Empty(t, started[0].input.ExecContext.UserJWT)
	}
}

// A run started again for its own work is the run that ended: an automation's
// goes on as the bot. What somebody wrote is answered as the owner, whatever is
// unread beside it. Each is the same whether the message still waits in the
// mailbox or a turn had taken it in.
func TestContinueQueued_WhoTheRestartedRunActsAs(t *testing.T) {
	testkit.Slow(t, "a DB-backed table over many chats")
	report, message, run, person := core.AgentMessageKindCompletion, core.AgentMessageKindMessage, core.AgentMessageKindRunMessage, core.AgentMessageKindHumanMessage
	for _, tc := range []struct {
		name       string
		mail       []core.AgentMessageKind
		ownerWrote bool
		want       runIdentity
	}{
		{name: "a sub-agent's report", mail: []core.AgentMessageKind{report}, want: botRun},
		{name: "a sub-agent's failure", mail: []core.AgentMessageKind{core.AgentMessageKindFailed}, want: botRun},
		{name: "a sub-agent's cancellation", mail: []core.AgentMessageKind{core.AgentMessageKindCancelled}, want: botRun},
		{name: "a sub-agent's message", mail: []core.AgentMessageKind{message}, want: botRun},
		{name: "a report beside another run's message", mail: []core.AgentMessageKind{run, report}, want: botRun},
		{name: "a report after the owner wrote", mail: []core.AgentMessageKind{report}, ownerWrote: true},
		{name: "the owner's message", mail: []core.AgentMessageKind{person}, ownerWrote: true},
		{name: "the owner's message beside a report", mail: []core.AgentMessageKind{report, person}, ownerWrote: true},
	} {
		for _, takenIn := range []bool{false, true} {
			name := tc.name + ", queued"
			if takenIn {
				name = tc.name + ", taken in"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newBotRunFixture(t, false)
				for _, kind := range tc.mail {
					f.queueMail(t, kind)
				}
				if tc.ownerWrote {
					f.ownerWrites(t)
				}
				if takenIn {
					drainThreadMailbox(t, f.repo, f.chatID, f.threadID)
				}

				started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

				require.NoError(t, err)
				require.True(t, started)
				requireIdentity(t, f.temporal.runsStarted(), tc.want)
			})
		}
	}
}

// Somebody else's message in an automation's chat, which records no turn of
// the owner's, is a person's all the same.
func TestContinueQueued_APersonsMessageIsNeverAnsweredAsTheBot(t *testing.T) {
	t.Parallel()
	for _, takenIn := range []bool{false, true} {
		f := newBotRunFixture(t, false)
		f.queueMail(t, core.AgentMessageKindHumanMessage)
		if takenIn {
			drainThreadMailbox(t, f.repo, f.chatID, f.threadID)
		}

		_, err := f.svc.ContinueQueued(f.ctx, f.chatID)

		require.NoError(t, err)
		started := f.temporal.runsStarted()
		require.Len(t, started, 1)
		assert.Empty(t, v2.ActingIdentity(started[0].input.Inputs))
	}

	// One saved without the mailbox, as a send to an ended run is: signed, or
	// not, as one sent with the command-line login. The second is beside what
	// the trigger started the run with, which no reply has followed yet.
	for name, author := range map[string]db.MessageAuthor{"signed": {UserID: "u-dana", Name: "Dana"}, "unsigned": {}} {
		for _, replied := range []bool{true, false} {
			f := newBotRunFixture(t, false)
			if !replied {
				f = newContinueFixture(t, false)
				launchByTrigger(t, f.ctx, f.repo, f.chatID)
				f.temporal.lastInputs[v2.InputKeyUnattended] = true
				f.temporal.lastInputs[v2.InputKeyActingIdentity] = botRun.ActingIdentity
			}
			_, err := messagewrite.Over(f.repo).SaveMessageToThread(db.WithMessageAuthor(f.ctx, author), f.chatID, f.threadID,
				int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "and the docs?", &f.threadID, nil, nil)
			require.NoError(t, err)

			_, err = f.svc.ContinueQueued(f.ctx, f.chatID)

			require.NoError(t, err)
			started := f.temporal.runsStarted()
			require.Len(t, started, 1)
			assert.Empty(t, v2.ActingIdentity(started[0].input.Inputs), name)
		}
	}
}

// A user-role message a step of the workflow wrote is the run's own work.
func TestContinueQueued_AWorkflowStepsMessageKeepsTheRunsIdentity(t *testing.T) {
	t.Parallel()
	f := newBotRunFixture(t, false)
	activity := "save-1"
	window, err := store.GetLatestContextWindow(f.ctx, f.repo.ORM(), f.threadID)
	require.NoError(t, err)
	require.NoError(t, messagewrite.Over(f.repo).CreateNumberedMessage(f.ctx, &db.Message{
		ID: uuid.NewString(), ChatID: f.chatID, ThreadID: f.threadID, ContextWindowID: window.ID,
		Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, ActivityID: &activity, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}))

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	require.True(t, started)
	requireIdentity(t, f.temporal.runsStarted(), botRun)
}

// The run ended before its first reply: what the trigger started it with is
// still unanswered, and is answered as the run it started.
func TestContinueQueued_ATriggersStartIsAnsweredAsItsRun(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(*testing.T) continueFixture{
		"with a message": func(t *testing.T) continueFixture { return newContinueFixture(t, false) },
		"without one, queued for its machine": func(t *testing.T) continueFixture {
			f := newMessagelessContinueFixture(t, false)
			f.queueForMachine(t)
			return f
		},
		"beside another run's message, queued for its machine": func(t *testing.T) continueFixture {
			f := newMessagelessContinueFixture(t, false)
			f.queueForMachine(t)
			f.queueMail(t, core.AgentMessageKindRunMessage)
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			launchByTrigger(t, f.ctx, f.repo, f.chatID)
			f.temporal.lastInputs[v2.InputKeyUnattended] = true
			f.temporal.lastInputs[v2.InputKeyActingIdentity] = botRun.ActingIdentity
			f.temporal.lastInputs[v2.InputKeyAutomation] = botRun.Automation

			started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

			require.NoError(t, err)
			require.True(t, started)
			requireIdentity(t, f.temporal.runsStarted(), botRun)
		})
	}
}

// The bot is an unattended run's identity only: recorded inputs that say
// otherwise do not make a run the bot's. Nor is a person's chat's run looked up.
func TestContinueQueued_IdentityHeldToTheLaunchersRules(t *testing.T) {
	t.Parallel()

	f := newBotRunFixture(t, false)
	delete(f.temporal.lastInputs, v2.InputKeyUnattended)
	f.queueMail(t, core.AgentMessageKindCompletion)
	_, err := f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	requireIdentity(t, f.temporal.runsStarted(), runIdentity{Unattended: true})

	f = newContinueFixture(t, false)
	f.reply(t)
	f.queueMail(t, core.AgentMessageKindCompletion)
	_, err = f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	requireIdentity(t, f.temporal.runsStarted(), runIdentity{})
	assert.Zero(t, f.temporal.historyReads)
}

// Another run's message starts no run, so neither does one a run left behind:
// not in place, not afresh, not in a person's chat either. The sender's message
// is marked undelivered and the chat is told, once.
func TestContinueQueued_OtherRunsMessagesStartNothing(t *testing.T) {
	testkit.Slow(t, "a DB-backed table over many chats")
	for name, ended := range map[string]struct{ replays, gone bool }{
		"history replays":          {replays: true},
		"history does not":         {},
		"Temporal has no such run": {gone: true},
	} {
		for _, automation := range []bool{true, false} {
			for _, takenIn := range []bool{false, true} {
				f := newBotRunFixture(t, ended.replays)
				if !automation {
					f = newContinueFixture(t, ended.replays)
					f.reply(t)
				}
				f.temporal.gone = ended.gone
				ids := []string{f.queueMail(t, core.AgentMessageKindRunMessage), f.queueMail(t, core.AgentMessageKindRunMessage)}
				want := core.AgentMessageStatusUndelivered
				if takenIn {
					drainThreadMailbox(t, f.repo, f.chatID, f.threadID)
					want = core.AgentMessageStatusDelivered
				}

				for range 3 {
					started, err := f.svc.ContinueQueued(f.ctx, f.chatID)
					require.NoError(t, err)
					assert.False(t, started, name)
				}

				assert.Empty(t, f.temporal.runsStarted(), name)
				assert.Zero(t, f.pause.resetCount(), name)
				for _, id := range ids {
					row, err := store.GetAgentMessage(f.ctx, f.repo.ORM(), id)
					require.NoError(t, err)
					assert.Equal(t, want, row.Status, name)
				}
				assert.Equal(t, []string{"2 messages from other runs were not read, because this run had ended."}, f.systemNotes(t), name)
				wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
				require.NoError(t, err)
				assert.Equal(t, db.Failed(), wf.Status, name)
				unread, err := store.CountUnreadRunMessages(f.ctx, f.repo.ORM(), f.threadID)
				require.NoError(t, err)
				assert.EqualValues(t, 2, unread, name)
			}
		}
	}
}

// A run that ended waiting for its machine was not started by another run's
// message, so it is owed whatever is unread beside it. What it was started for
// may not be in the root thread: here it is the owner's message to a sub-agent
// that had stopped.
func TestContinueQueued_ARunQueuedForItsMachineStartsBesideAnotherRunsMessage(t *testing.T) {
	t.Parallel()
	for name, replays := range map[string]bool{"resumed in place": true, "started afresh": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newContinueFixture(t, replays)
			f.reply(t)
			child := uuid.NewString()
			_, err := rowreads.Of(f.repo).CreateThread(f.ctx, &db.Thread{
				ID: child, ChatID: f.chatID, ParentThreadID: &f.threadID, Origin: db.ThreadOriginSpawn,
				Status: db.ThreadStatusFailed, CreatedAt: time.Now().UTC(), WorkflowID: &child,
			})
			require.NoError(t, err)
			toChild := uuid.NewString()
			require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
				ID: toChild, ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: child,
				Kind: core.AgentMessageKindHumanMessage, Body: "carry on", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
			}))
			fromRun := f.queueMail(t, core.AgentMessageKindRunMessage)
			f.queueForMachine(t)

			assert.Equal(t, 1, f.continueConcurrently(t, 3))

			assert.Equal(t, 1, f.pause.resetCount()+len(f.temporal.runsStarted()))
			assert.False(t, f.queuedForMachine(t))
			for _, id := range []string{toChild, fromRun} {
				row, err := store.GetAgentMessage(f.ctx, f.repo.ORM(), id)
				require.NoError(t, err)
				assert.Equal(t, core.AgentMessageStatusQueued, row.Status, "the run reads it")
			}
			if !replays {
				requireIdentity(t, f.temporal.runsStarted(), runIdentity{})
				assert.True(t, f.temporal.runsStarted()[0].input.Resume.ResumeAllStopped, "the sub-agent goes on too")
			}
		})
	}
}

// A thread parked on a question keeps its mail: the answer resumes the run,
// which then reads it. So the chat is not told it went unread.
func TestContinueQueued_OtherRunsMessagesWaitBehindAQuestion(t *testing.T) {
	t.Parallel()
	f := newBotRunFixture(t, false)
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(f.ctx, &db.Question{
		ID: uuid.NewString(), ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID,
		ThreadID: f.threadID, StepID: "execute_tools", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
	}))
	id := f.queueMail(t, core.AgentMessageKindRunMessage)

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.False(t, started)
	row, err := store.GetAgentMessage(f.ctx, f.repo.ORM(), id)
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusQueued, row.Status)
	assert.Empty(t, f.systemNotes(t))
}

// arrivingMail queues a person's message just before the mail of other runs is
// marked, as a send that does not wait for the chat's lock can.
type arrivingMail struct {
	Mailbox
	arrive func()
}

func (m arrivingMail) MarkUndelivered(ctx context.Context, chatID, threadID string, ids []string) (int64, error) {
	m.arrive()
	return m.Mailbox.MarkUndelivered(ctx, chatID, threadID, ids)
}

// A person's message that arrives meanwhile is not lost with them: it stays
// queued for the run its own send starts, or for the next call here.
func TestContinueQueued_AMessageArrivingMeanwhileIsNotMarked(t *testing.T) {
	t.Parallel()
	f := newBotRunFixture(t, false)
	f.queueMail(t, core.AgentMessageKindRunMessage)
	var arrived string
	mailbox := f.svc.deps.Mailbox
	f.svc.deps.Mailbox = arrivingMail{Mailbox: mailbox, arrive: func() { arrived = f.queueMail(t, core.AgentMessageKindHumanMessage) }}

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.False(t, started)
	row, err := store.GetAgentMessage(f.ctx, f.repo.ORM(), arrived)
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusQueued, row.Status)

	f.svc.deps.Mailbox = mailbox
	started, err = f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.True(t, started)
}

// A run whose identity cannot be read is never started as the owner instead.
// If a later read may succeed, a chat queued for its machine stays queued; if
// none can, the chat is told, and the owner's next message continues it.
func TestContinueQueued_UnreadableIdentityStartsNothing(t *testing.T) {
	testkit.Slow(t, "a DB-backed table over many chats")
	unavailable := serviceerror.NewUnavailable("frontend unreachable")
	undecodable, err := rtemporal.NewFlexibleDataConverter().ToPayloads("not a workflow input")
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		unread func(*endedRunTemporalClient)
		gone   bool
	}{
		{name: "Temporal is unreachable", unread: func(c *endedRunTemporalClient) { c.historyErr = unavailable }},
		{name: "the history is gone", unread: func(c *endedRunTemporalClient) { c.historyErr = serviceerror.NewNotFound("no such execution") }, gone: true},
		{name: "the input cannot be decoded", unread: func(c *endedRunTemporalClient) { c.startInput = undecodable }, gone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBotRunFixture(t, false)
			f.queueMail(t, core.AgentMessageKindCompletion)
			f.queueForMachine(t)
			tc.unread(f.temporal)

			started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

			assert.False(t, started)
			assert.Empty(t, f.temporal.runsStarted())
			assert.Equal(t, !tc.gone, f.queuedForMachine(t))
			if tc.gone {
				require.NoError(t, err)
				assert.Equal(t, []string{identityGoneNote}, f.systemNotes(t))
				return
			}
			require.ErrorIs(t, err, unavailable)
			assert.Empty(t, f.systemNotes(t))

			f.temporal.historyErr = nil
			started, err = f.svc.ContinueQueued(f.ctx, f.chatID)
			require.NoError(t, err)
			assert.True(t, started)
			requireIdentity(t, f.temporal.runsStarted(), botRun)
		})
	}
}

// Which read failures no later attempt can get past.
func TestStartInputError(t *testing.T) {
	t.Parallel()
	for _, err := range []error{serviceerror.NewNotFound("gone"), rtemporal.ErrNoStartEvent, claimcheck.ErrNotFound} {
		assert.ErrorIs(t, startInputError(err), errStartInputGone)
		assert.ErrorIs(t, startInputError(err), err)
	}
	for _, err := range []error{errors.New("connection reset"), claimcheck.ErrNoStore, context.DeadlineExceeded} {
		assert.NotErrorIs(t, startInputError(err), errStartInputGone)
	}
}

// Results of waits beside a sub-agent's report are one run's work: the run that
// ended answers both.
func TestContinueQueued_WaitResultBesideAReportKeepsTheRunsIdentity(t *testing.T) {
	t.Parallel()
	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	launchByTrigger(t, f.ctx, f.repo, f.chatID)
	f.temporal.lastInputs = map[string]interface{}{
		v2.InputKeyUnattended: true, v2.InputKeyActingIdentity: botRun.ActingIdentity, v2.InputKeyAutomation: botRun.Automation,
	}
	queueWaitResultRow(t, f, f.resolvedWait(t, botRun))
	call := uuid.NewString()
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
		ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID, ToolCallID: &call,
		Kind: core.AgentMessageKindCompletion, Body: "done", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}))

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	require.True(t, started)
	requireIdentity(t, f.temporal.runsStarted(), botRun)
}
