// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/providerbackoff/providerbackofftest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/reconciliation"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// waitTemporalClient is endedRunTemporalClient that also records the thread
// doorbells it is rung with.
type waitTemporalClient struct {
	*endedRunTemporalClient

	wakeMu sync.Mutex
	wakes  []threadwake.Signal
}

func (c *waitTemporalClient) SignalWorkflow(ctx context.Context, workflowID, runID, name string, arg interface{}) error {
	if s, ok := arg.(threadwake.Signal); ok && name == v2.ThreadWakeSignalName {
		c.wakeMu.Lock()
		c.wakes = append(c.wakes, s)
		c.wakeMu.Unlock()
		c.mu.Lock()
		closed := c.status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING
		c.mu.Unlock()
		if closed {
			return assert.AnError
		}
		return nil
	}
	return c.endedRunTemporalClient.SignalWorkflow(ctx, workflowID, runID, name, arg)
}

func (c *waitTemporalClient) threadWakes() []threadwake.Signal {
	c.wakeMu.Lock()
	defer c.wakeMu.Unlock()
	return append([]threadwake.Signal(nil), c.wakes...)
}

type waitFixture struct {
	ctx      context.Context
	repo     *db.TestDB
	chatID   string
	threadID string
	temporal *waitTemporalClient
	pause    *resetPause
	svc      *Service
}

// newWaitFixture is a chat whose agent registered a wait and ended its turn:
// its root run is rootStatus in the database and temporalStatus in Temporal,
// and its last turn is the agent's.
func newWaitFixture(t *testing.T, rootStatus db.WorkflowStatus, temporalStatus enums.WorkflowExecutionStatus) waitFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", rootStatus)
	_, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.rootThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER),
		"open the PR and tell me when it merges", &fx.rootThreadID, nil, nil)
	require.NoError(t, err)
	_, err = messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.rootThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT),
		"Waiting for the merge.", &fx.rootThreadID, nil, nil)
	require.NoError(t, err)
	seedSelection(t, ctx, repo, fx.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "claude-opus"}})

	temporal := &waitTemporalClient{endedRunTemporalClient: &endedRunTemporalClient{status: temporalStatus}}
	pause := &resetPause{repo: repo}
	svc := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()),
			Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()),
			ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Temporal:      temporal,
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Waits:         store.NewWaitExtStore(repo.ORM()),
			PersonTurns:   store.NewChatExtStore(repo.ORM()),
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Waits: providerbackofftest.New(t, repo),
			Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: pause}),
	}
	return waitFixture{ctx: ctx, repo: repo, chatID: fx.chatID, threadID: fx.rootThreadID, temporal: temporal, pause: pause, svc: svc}
}

// resolvedWait stores a wait the chat's agent registered with identity
// (as the server records it from the registering run) and resolves it met.
func (f waitFixture) resolvedWait(t *testing.T, identity runIdentity) *core.Wait {
	t.Helper()
	conditions, err := json.Marshal([]json.RawMessage{
		json.RawMessage(`{"githubPullRequest":{"repository":"reliant-labs/reliant","number":1234,"until":"UNTIL_MERGED"}}`),
	})
	require.NoError(t, err)
	w, created, err := store.InsertWait(f.ctx, f.repo.ORM(), &core.Wait{
		ID: "w_" + uuid.NewString(), OrgID: "org-1", UserID: "test-user", ChatID: f.chatID, ThreadID: f.threadID,
		ToolCallID: "call-" + uuid.NewString(), Title: "PR #1234 merged", Mode: core.WaitModeAny,
		Conditions: conditions, ResumeNote: "Rebase #1240 onto main.", Deadline: time.Now().Add(72 * time.Hour),
		State: core.WaitOpen, ActingIdentity: identity.ActingIdentity, Automation: identity.Automation, Unattended: identity.Unattended,
	}, nil)
	require.NoError(t, err)
	require.True(t, created)
	resolved, err := store.ResolveWait(f.ctx, f.repo.ORM(), w.ID, core.WaitOutcomeMet,
		json.RawMessage(`{"met":[{"index":0,"evidence":{"merge_commit":"3f9c2ab"}}]}`))
	require.NoError(t, err)
	require.NotNil(t, resolved)
	return resolved
}

func (f waitFixture) wait(t *testing.T, id string) *core.Wait {
	t.Helper()
	w, err := store.GetWait(f.ctx, f.repo.ORM(), id)
	require.NoError(t, err)
	require.NotNil(t, w)
	return w
}

func (f waitFixture) mailbox(t *testing.T) []*db.AgentMessage {
	t.Helper()
	rows, err := store.NewAgentMessageExtStore(f.repo.ORM()).ListQueuedAgentMessagesForThread(f.ctx, f.threadID)
	require.NoError(t, err)
	return rows
}

var botRun = runIdentity{ActingIdentity: string(core.ActingIdentityApp), Automation: "pr-shepherd", Unattended: true}

// A wait that resolves while its chat's run is still going is read by that
// run: the result is queued for the waiting thread and its doorbell rung —
// as the server, not the user — and no run is started beside it.
func TestDeliverWaitResult_LiveRunIsWokenNotRestarted(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	w := f.resolvedWait(t, botRun)

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitWokeRun, delivery)
	assert.Empty(t, f.temporal.runsStarted(), "a live run reads it; nothing is started")
	wakes := f.temporal.threadWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, f.threadID, wakes[0].Thread)
	assert.Equal(t, threadwake.ReasonMailbox, wakes[0].Reason)
	assert.False(t, wakes[0].FromUser, "the result is not the user's input: a thread parked on a question keeps waiting")

	rows := f.mailbox(t)
	require.Len(t, rows, 1)
	assert.Equal(t, waitResultMessageID(w.ID), rows[0].ID)
	assert.Equal(t, core.AgentMessageKindWaitResult, rows[0].Kind)
	require.NotNil(t, rows[0].ToolCallID)
	assert.Equal(t, w.ToolCallID, *rows[0].ToolCallID)
	assert.Equal(t, "Wait resolved: PR #1234 merged", rows[0].Subject)
	assert.Contains(t, rows[0].Body, "Wait resolved: PR #1234 merged")
	assert.Contains(t, rows[0].Body, "github.pr reliant-labs/reliant#1234 merged")
	assert.NotContains(t, rows[0].Body, "3f9c2ab", "the evidence is the envelope's")
	assert.Contains(t, rows[0].Body, "Your note: Rebase #1240 onto main.")

	delivered := f.wait(t, w.ID)
	assert.Equal(t, core.WaitDelivered, delivered.State)
	assert.Equal(t, waitResultMessageID(w.ID), delivered.DeliveredMessageID)
}

// The common case: the agent ended its turn, the run completed, the machine
// slept. The result starts the chat's next run — with Resume set, so its
// preflight wakes the machine without the user's sign-in — as the run that
// registered the wait: the bot, for the automation, unattended.
func TestDeliverWaitResult_CompletedRunRestartsAsTheRunThatWaited(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitStartedRun, delivery)
	started := f.temporal.runsStarted()
	require.Len(t, started, 1)
	run := started[0]
	assert.Equal(t, f.chatID, run.options.ID)
	assert.Equal(t, f.threadID, run.input.ExecContext.Thread)
	assert.NotNil(t, run.input.Resume, "Resume is what lets the preflight wake the machine on the owner's behalf")
	assert.Equal(t, "app", run.input.Inputs[v2.InputKeyActingIdentity])
	assert.Equal(t, "pr-shepherd", run.input.Inputs[v2.InputKeyAutomation])
	assert.Equal(t, true, run.input.Inputs[v2.InputKeyUnattended])
	assert.NotContains(t, run.input.Inputs, v2.InputKeyLaunchRun, "it continues the run that waited; it is not the launch")
	assert.Equal(t, map[string]interface{}{"id": "claude-opus"}, run.input.Inputs["model"], "the chat's stored selection, as on every resume")

	require.Len(t, f.mailbox(t), 1, "the new run's first call_llm drains the result")
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Active(), wf.Status, "recorded running before the lock is released")
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// A wait an owner's run registered resumes as the owner: there is nothing to
// carry.
func TestDeliverWaitResult_OwnerWaitResumesAsTheOwner(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, runIdentity{})

	_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	started := f.temporal.runsStarted()
	require.Len(t, started, 1)
	assert.NotContains(t, started[0].input.Inputs, v2.InputKeyActingIdentity)
	assert.NotContains(t, started[0].input.Inputs, v2.InputKeyAutomation)
	assert.NotContains(t, started[0].input.Inputs, v2.InputKeyUnattended)
}

// A resume restores at most what the registering run held, under the
// launcher's own rules, and never anything once a person has spoken in the
// chat: a wait can never be the way a run gains an identity.
func TestDeliverWaitResult_ResumeCannotGainIdentity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		recorded   runIdentity
		personTurn bool
		want       runIdentity
	}{
		{
			name:     "the bot never rides an attended run",
			recorded: runIdentity{ActingIdentity: "app", Automation: "pr-shepherd"},
			want:     runIdentity{},
		},
		{
			name:     "an identity the launcher never writes is dropped",
			recorded: runIdentity{ActingIdentity: "root", Automation: "x", Unattended: true},
			want:     runIdentity{Unattended: true},
		},
		{
			name:       "a person who spoke since acts as themselves",
			recorded:   botRun,
			personTurn: true,
			want:       runIdentity{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			w := f.resolvedWait(t, tc.recorded)
			if tc.personTurn {
				require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
			}

			_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

			require.NoError(t, err)
			started := f.temporal.runsStarted()
			require.Len(t, started, 1)
			inputs := started[0].input.Inputs
			got := runIdentity{Unattended: v2.IsUnattended(inputs)}
			got.ActingIdentity, _ = inputs[v2.InputKeyActingIdentity].(string)
			got.Automation, _ = inputs[v2.InputKeyAutomation].(string)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("an unreadable person turn resumes as the owner", func(t *testing.T) {
		t.Parallel()

		f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
		f.svc.deps.PersonTurns = nil
		w := f.resolvedWait(t, botRun)

		_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

		require.NoError(t, err)
		started := f.temporal.runsStarted()
		require.Len(t, started, 1)
		assert.NotContains(t, started[0].input.Inputs, v2.InputKeyActingIdentity)
		assert.False(t, v2.IsUnattended(started[0].input.Inputs))
	})
}

// A thread parked on a blocking question gets the result in its mailbox and
// nothing else: no doorbell, no run. It reads it after the question it is
// waiting on is answered.
func TestDeliverWaitResult_ParkedOnABlockingQuestionOnlyQueues(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(f.ctx, &db.Question{
		ID: uuid.NewString(), ChatID: f.chatID, WorkflowID: f.threadID, TemporalWorkflowID: f.threadID,
		ThreadID: f.threadID, StepID: "execute_tools", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
	}))
	w := f.resolvedWait(t, botRun)

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitQueued, delivery)
	assert.Empty(t, f.temporal.threadWakes(), "no doorbell: it would act on the question the thread waits on")
	assert.Empty(t, f.temporal.runsStarted())
	assert.Len(t, f.mailbox(t), 1)
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// Deliverers race (two scanners, a retry): one message, one run.
func TestDeliverWaitResult_CalledTwiceDeliversOnce(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)

	var wg sync.WaitGroup
	var mu sync.Mutex
	deliveries := map[WaitDelivery]int{}
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := f.svc.DeliverWaitResult(f.ctx, w.ID)
			assert.NoError(t, err)
			mu.Lock()
			deliveries[d]++
			mu.Unlock()
		}()
	}
	wg.Wait()

	assert.Equal(t, map[WaitDelivery]int{WaitStartedRun: 1, WaitNothingOwed: 4}, deliveries)
	assert.Len(t, f.temporal.runsStarted(), 1, "one run, never two")
	assert.Len(t, f.mailbox(t), 1, "one message")

	again, err := f.svc.DeliverWaitResult(f.ctx, w.ID)
	require.NoError(t, err)
	assert.Equal(t, WaitNothingOwed, again)
}

// A retry after the message was queued but before the wait was recorded
// delivered (a crash between the two) finishes the job without a second
// message, and without a run when the first one's turn already read it.
func TestDeliverWaitResult_RetryAfterTheResultWasReadOnlyRecordsIt(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
		ID: waitResultMessageID(w.ID), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
		Kind: core.AgentMessageKindWaitResult, Body: "Wait resolved", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}))
	_, err := store.NewAgentMessageExtStore(f.repo.ORM()).MarkAgentMessagesDelivered(f.ctx, []string{waitResultMessageID(w.ID)}, time.Now(), "")
	require.NoError(t, err)

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitAlreadyRead, delivery)
	assert.Empty(t, f.temporal.runsStarted())
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// The routing failed after the result was queued, and the orphaned-mailbox
// sweep then marked the row undelivered: no turn read it, so the retry queues
// it again and starts the run that reads it.
func TestDeliverWaitResult_RetryAfterTheSweepQueuesTheResultAgain(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)
	queueWaitResultRow(t, f, w)
	swept, err := store.MarkQueuedAgentMessagesUndeliveredForThread(f.ctx, f.repo.ORM(), f.threadID)
	require.NoError(t, err)
	require.EqualValues(t, 1, swept)

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitStartedRun, delivery)
	assert.Len(t, f.temporal.runsStarted(), 1)
	rows := f.mailbox(t)
	require.Len(t, rows, 1, "the result is there for the run to read")
	assert.Equal(t, waitResultMessageID(w.ID), rows[0].ID)
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// failingQuestions fails the read delivery makes once the result is queued and
// before the thread is revived for a run.
type failingQuestions struct{ Questions }

func (failingQuestions) PendingQuestionsByThread(context.Context, string) (map[string]*db.Question, error) {
	return nil, assert.AnError
}

// A delivery that fails after queueing leaves the wait owed. The sweep may take
// the row meanwhile, and the retry still gets it read, once.
func TestDeliverWaitResult_FailureAfterQueueingIsRetried(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)
	questions := f.svc.deps.Questions
	f.svc.deps.Questions = failingQuestions{Questions: questions}

	_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, core.WaitResolved, f.wait(t, w.ID).State)
	assert.Empty(t, f.temporal.runsStarted())
	swept, err := store.MarkQueuedAgentMessagesUndeliveredForThread(f.ctx, f.repo.ORM(), f.threadID)
	require.NoError(t, err)
	require.EqualValues(t, 1, swept)

	f.svc.deps.Questions = questions
	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitStartedRun, delivery)
	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Len(t, f.mailbox(t), 1)
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// sweepingWaits marks the thread's queued mail undelivered as the wait is
// routed: PersonTurns is read once the result is queued and before a run is
// started for it.
type sweepingWaits struct {
	PersonTurns
	sweep func()
}

func (s sweepingWaits) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	s.sweep()
	return s.PersonTurns.ChatPersonTurnAt(ctx, chatID)
}

// The sweep takes the row between the queueing and the run: the wait is not
// recorded delivered, and the scanner's retry delivers it.
func TestDeliverWaitResult_SweptWhileRoutedStaysOwed(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)
	turns := f.svc.deps.PersonTurns
	f.svc.deps.PersonTurns = sweepingWaits{PersonTurns: turns, sweep: func() {
		_, err := store.MarkQueuedAgentMessagesUndeliveredForThread(f.ctx, f.repo.ORM(), f.threadID)
		assert.NoError(t, err)
	}}

	_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.Error(t, err)
	assert.Equal(t, core.WaitResolved, f.wait(t, w.ID).State)

	f.svc.deps.PersonTurns = turns
	_, err = f.svc.DeliverWaitResult(f.ctx, w.ID)
	require.NoError(t, err)
	assert.Len(t, f.mailbox(t), 1)
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
}

// deliveringTemporal is the reconciler's Temporal client: it answers the
// first question about the run, then lets deliver run before the reconciler
// acts on the answer.
type deliveringTemporal struct {
	*waitTemporalClient
	once    sync.Once
	deliver func()
}

func (c *deliveringTemporal) DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	resp, err := c.waitTemporalClient.DescribeWorkflowExecution(ctx, workflowID, runID)
	c.once.Do(c.deliver)
	return resp, err
}

// The sweep sees the old run closed, and the whole delivery happens before it
// marks anything. The wait is recorded delivered, so nothing would queue the
// result again: the sweep must leave it for the run that was started.
func TestDeliverWaitResult_SweepThatSawTheOldRunClosedLeavesTheResult(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	now := time.Now().UTC()
	_, err := rowreads.StatusesOf(f.repo).UpdateThreadStatus(f.ctx, f.threadID, db.ThreadStatusCompleted, &now)
	require.NoError(t, err)
	w := f.resolvedWait(t, botRun)
	// The row a failed first attempt left, which is what the sweep finds.
	queueWaitResultRow(t, f, w)

	delivered := false
	temporal := &deliveringTemporal{waitTemporalClient: f.temporal, deliver: func() {
		delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)
		assert.NoError(t, err)
		assert.Equal(t, WaitStartedRun, delivery)
		delivered = true
	}}
	orm := f.repo.ORM()
	rec := reconciliation.New(reconciliation.Deps{
		Store: catalogpintest.Repo(t, f.repo), Messages: messagewrite.Over(f.repo), PendingApprovals: store.NewApprovalExtStore(orm),
		RunEvents: runevents.NewStore(orm), Chats: store.NewChatsWithActivityExtStore(orm), ToolCalls: store.NewToolCallExtStore(orm),
		Workflows: store.NewWorkflowExtStore(orm), Daemons: store.NewDaemonExtStore(orm), Questions: store.NewQuestionExtStore(orm),
		Temporal: temporal, Config: reconciliation.DefaultConfig(), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(orm), Announcer: chatupdates.Over(f.repo)}), Orphans: store.NewAgentMessageExtStore(orm),
	})
	rec.SetRunControlLocks(locks.NewFromORM(orm))

	_, errs := rec.ReconcileRunningWorkflows(f.ctx)

	require.Empty(t, errs)
	require.True(t, delivered, "the sweep asked about the run")
	assert.Equal(t, core.WaitDelivered, f.wait(t, w.ID).State)
	rows := f.mailbox(t)
	require.Len(t, rows, 1, "the result is there for the run to read")
	assert.Equal(t, waitResultMessageID(w.ID), rows[0].ID)
}

// A completed run still open in Temporal takes the result in its end-of-run
// window. The doorbell says whether its successor keeps the run's identity:
// as a run started for the result does, so not for an owner's wait, nor once a
// person has spoken.
func TestDeliverWaitResult_DoorbellSaysWhetherTheRunKeepsItsIdentity(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		recorded   runIdentity
		personTurn bool
		want       bool
	}{
		{name: "the bot's wait", recorded: botRun, want: true},
		{name: "the owner's wait", recorded: runIdentity{}},
		{name: "a person spoke since", recorded: botRun, personTurn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
			w := f.resolvedWait(t, tc.recorded)
			if tc.personTurn {
				require.NoError(t, rowreads.Of(f.repo).RecordChatPersonTurn(f.ctx, f.chatID, "test-user"))
			}

			delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

			require.NoError(t, err)
			assert.Equal(t, WaitWokeRun, delivery)
			wakes := f.temporal.threadWakes()
			require.Len(t, wakes, 1)
			assert.Equal(t, tc.want, wakes[0].KeepsRunIdentity)
		})
	}
}

// An archived chat is owed nothing: the wait is cancelled, keeping what
// decided it, and nothing is queued or started.
func TestDeliverWaitResult_ArchivedChatCancelsTheWait(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	w := f.resolvedWait(t, botRun)
	// The row alone: the archive clients use (chatwrite) cancels the wait itself.
	require.NoError(t, store.UpdateChatState(f.ctx, f.repo.ORM(), f.chatID, core.ChatStateArchived, nil, time.Now()))

	delivery, err := f.svc.DeliverWaitResult(f.ctx, w.ID)

	require.NoError(t, err)
	assert.Equal(t, WaitCancelledArchived, delivery)
	cancelled := f.wait(t, w.ID)
	assert.Equal(t, core.WaitCancelled, cancelled.State)
	assert.JSONEq(t, `"chat_archived"`, string(mustJSONField(t, cancelled.OutcomeDetail, "by")))
	assert.JSONEq(t, `"met"`, string(mustJSONField(t, cancelled.OutcomeDetail, "original_outcome")))
	assert.Empty(t, f.mailbox(t))
	assert.Empty(t, f.temporal.runsStarted())
}

// A run started for a wait's result whose machine never came back is
// continued by ContinueQueued when it does — still as the run that waited,
// because a wait's result is all the thread owes.
func TestContinueQueued_WaitResultKeepsTheRunsIdentity(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	w := f.resolvedWait(t, botRun)
	queueWaitResultRow(t, f, w)

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.True(t, started)
	runsStarted := f.temporal.runsStarted()
	require.Len(t, runsStarted, 1)
	assert.Equal(t, "app", runsStarted[0].input.Inputs[v2.InputKeyActingIdentity])
	assert.Equal(t, true, runsStarted[0].input.Inputs[v2.InputKeyUnattended])
}

// A person's message owed beside the result makes the run theirs: it is
// answered as the owner.
func TestContinueQueued_PersonsMessageBesideAWaitResultRunsAsTheOwner(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	w := f.resolvedWait(t, botRun)
	queueWaitResultRow(t, f, w)
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
		ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
		Kind: core.AgentMessageKindHumanMessage, Body: "also bump the version", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}))

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.True(t, started)
	runsStarted := f.temporal.runsStarted()
	require.Len(t, runsStarted, 1)
	assert.NotContains(t, runsStarted[0].input.Inputs, v2.InputKeyActingIdentity)
	assert.False(t, v2.IsUnattended(runsStarted[0].input.Inputs))
}

func queueWaitResultRow(t *testing.T, f waitFixture, w *core.Wait) {
	t.Helper()
	toolCallID := w.ToolCallID
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
		ID: waitResultMessageID(w.ID), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
		Kind: core.AgentMessageKindWaitResult, Body: waitResultBody(w, time.Now()), ToolCallID: &toolCallID,
		Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}))
}

func mustJSONField(t *testing.T, doc json.RawMessage, key string) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(doc, &fields))
	return fields[key]
}

func TestWaitResultBody_TimedOutSaysSoAndOffersToWaitAgain(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	resolved := created.Add(72 * time.Hour)
	checked := resolved.Add(-2 * time.Minute)
	body := waitResultBody(&core.Wait{
		Title: "PR #1234 merged", Outcome: core.WaitOutcomeTimedOut, CreatedAt: created, ResolvedAt: &resolved,
		LastCheckedAt: &checked, Mode: core.WaitModeAll,
		Conditions: json.RawMessage(`[{"timeAt":{"at":"2026-12-19T09:00:00Z"}}]`),
	}, resolved)

	assert.Equal(t, "Wait timed out after 3d0h: PR #1234 merged did not happen by the deadline.\n"+
		"Last checked 2m0s ago.\n"+
		"Condition (all): time.at 2026-12-19 09:00Z\n"+
		"Decide whether to wait again (wait_for) or carry on without it.", body)
}

// The visible message states the outcome, the title, the conditions and the
// note. Failures also keep their error visible until wait details are available.
func TestWaitResultBody_StatesTheOutcomeAndFailureReason(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	resolved := created.Add(3 * time.Hour)
	const conditions = "Condition (any): github.pr acme/shop#7 merged\nYour note: Rebase."
	const again = "\nDecide whether to wait again (wait_for) or carry on without it."
	for outcome, want := range map[core.WaitOutcome]string{
		core.WaitOutcomeMet:      "Wait resolved: PR #7 merged — waited 3h0m.\nMet: github.pr acme/shop#7 merged\n" + conditions,
		core.WaitOutcomeTimedOut: "Wait timed out after 3h0m: PR #7 merged did not happen by the deadline.\n" + conditions + again,
		core.WaitOutcomeFailed:   "Wait failed after 3h0m: PR #7 merged — DETAIL_REASON.\n" + conditions + again,
	} {
		t.Run(string(outcome), func(t *testing.T) {
			body := waitResultBody(&core.Wait{
				Title: "PR #7 merged", Outcome: outcome, CreatedAt: created, ResolvedAt: &resolved, Mode: core.WaitModeAny,
				Conditions:    json.RawMessage(`[{"githubPullRequest":{"repository":"acme/shop","number":7,"until":"UNTIL_MERGED"}}]`),
				OutcomeDetail: json.RawMessage(`{"reason":"DETAIL_REASON","met":[{"index":0,"evidence":{"merge_commit":"DETAIL_EVIDENCE"}}]}`),
				LastError:     "DETAIL_LAST_ERROR", Degraded: "DETAIL_DEGRADED", ResumeNote: "Rebase.",
			}, resolved)
			assert.Equal(t, want, body)
			assert.NotContains(t, body, "DETAIL_EVIDENCE")
			assert.NotContains(t, body, "DETAIL_LAST_ERROR")
			assert.NotContains(t, body, "DETAIL_DEGRADED")
			if outcome != core.WaitOutcomeFailed {
				assert.NotContains(t, body, "DETAIL_REASON")
			}
		})
	}
}

// A missing outcome reason must not hide the last actionable error from the owner.
func TestWaitResultBody_FailureReasonFallbacks(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	resolved := created.Add(time.Hour)
	for _, tc := range []struct {
		name, detail, lastError, want string
	}{
		{"reason", `{"reason":"Access denied."}`, "older error", "Access denied"},
		{"last error", `{}`, "Reconnect GitHub.", "Reconnect GitHub"},
		{"invalid detail", `{`, "Reconnect GitHub.", "Reconnect GitHub"},
		{"no detail", "", "Reconnect GitHub.", "Reconnect GitHub"},
		{"nothing recorded", "", "", "its conditions could not be checked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := waitResultBody(&core.Wait{
				Title: "PR #7 merged", Outcome: core.WaitOutcomeFailed,
				CreatedAt: created, ResolvedAt: &resolved,
				OutcomeDetail: json.RawMessage(tc.detail), LastError: tc.lastError,
			}, resolved)
			assert.Equal(t, "Wait failed after 1h0m: PR #7 merged — "+tc.want+".\n"+
				"Decide whether to wait again (wait_for) or carry on without it.", body)
		})
	}
}
