// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"

	"connectrpc.com/connect"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// closingRunTemporalClient is a chat's run that is open when the send path
// checks it, and has CLOSED by the time the send path rings its doorbell —
// the window between the status read and the wake. Signalling a closed
// workflow is what Temporal answers NotFound to.
type closingRunTemporalClient struct {
	client.Client

	mu sync.Mutex
	// closeOnWake makes the first thread-wake find the run gone; onClose runs
	// as it closes (the closed run's own bookkeeping). With closeOnWake false,
	// wakeErr makes the wake fail while the run stays open.
	closeOnWake bool
	onClose     func()
	wakeErr     error
	closed      bool
	wakes       int
	// lastInputs is what the run's get_workflow_inputs query answers while it
	// is open (a closed run refuses it); onStart runs as a run is started.
	lastInputs map[string]interface{}
	onStart    func()
	started    []startedRun
	// startErr fails every ExecuteWorkflow.
	startErr error
	// runID is the run Temporal has, "run-1" when unset; terminated is the open
	// runs a start replaced (TERMINATE_EXISTING).
	runID      string
	terminated []string
	// stopping marks the open run as asked to cancel: it takes signals until it
	// has exited. describeErr fails every DescribeWorkflowExecution.
	stopping    bool
	describeErr error
}

func (c *closingRunTemporalClient) currentRunID() string {
	if c.runID == "" {
		return "run-1"
	}
	return c.runID
}

type startedRun struct {
	options client.StartWorkflowOptions
	input   v2.WorkflowInput
}

func (c *closingRunTemporalClient) DescribeWorkflowExecution(
	_ context.Context, workflowID, _ string,
) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.describeErr != nil {
		return nil, c.describeErr
	}
	status := enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	if c.closed {
		status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Status:    status,
			Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: c.currentRunID()},
		},
		WorkflowExtendedInfo: &workflowpb.WorkflowExecutionExtendedInfo{CancelRequested: c.stopping},
	}, nil
}

func (c *closingRunTemporalClient) SignalWorkflow(_ context.Context, _, _, name string, _ interface{}) error {
	c.mu.Lock()
	if name != v2.ThreadWakeSignalName {
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return serviceerror.NewNotFound("workflow execution already completed")
		}
		return nil
	}
	c.wakes++
	if !c.closed && c.closeOnWake {
		c.closed = true
		onClose := c.onClose
		c.mu.Unlock()
		if onClose != nil {
			onClose()
		}
		return serviceerror.NewNotFound("workflow execution already completed")
	}
	defer c.mu.Unlock()
	if c.closed {
		return serviceerror.NewNotFound("workflow execution already completed")
	}
	return c.wakeErr
}

func (c *closingRunTemporalClient) ExecuteWorkflow(
	_ context.Context, options client.StartWorkflowOptions, _ interface{}, args ...interface{},
) (client.WorkflowRun, error) {
	if c.onStart != nil {
		c.onStart()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.startErr != nil {
		return nil, c.startErr
	}
	run := startedRun{options: options}
	if len(args) == 1 {
		run.input, _ = args[0].(v2.WorkflowInput)
	}
	c.started = append(c.started, run)
	if !c.closed && options.WorkflowIDConflictPolicy == enums.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING {
		c.terminated = append(c.terminated, c.currentRunID())
	}
	return &fakeWorkflowRun{id: options.ID, runID: "run-new"}, nil
}

func (c *closingRunTemporalClient) QueryWorkflowWithOptions(_ context.Context, req *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.QueryType == "get_workflow_inputs" && c.lastInputs != nil {
		return fakeQueryResponse(req, c.closed, jsonEncodedValue{v: c.lastInputs}, nil)
	}
	return fakeQueryResponse(req, c.closed, nil, assertNotFound{})
}

func (c *closingRunTemporalClient) runsStarted() []startedRun {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]startedRun(nil), c.started...)
}

type jsonEncodedValue struct{ v interface{} }

func (e jsonEncodedValue) HasValue() bool { return e.v != nil }
func (e jsonEncodedValue) Get(ptr interface{}) error {
	raw, err := json.Marshal(e.v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, ptr)
}

func lateMessageService(repo *db.TestDB, temporal *closingRunTemporalClient) *Service {
	return &Service{deps: Deps{Writer: messagewrite.Over(repo), Repo: catalogpin.WithRepo(repo, mustPins(repo)), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil})}
}

func countOf(bodies []string, body string) int {
	n := 0
	for _, b := range bodies {
		if b == body {
			n++
		}
	}
	return n
}

// The run is open when SendMessage reads it, so the message is queued for the
// thread and the doorbell rung — and the run has closed in between, stamping
// the thread terminal, so the doorbell reaches nothing. No turn of the closed
// run will read the message, and the old code only logged the failed wake: the
// message sat unanswered until the user sent another. A run must be started
// for it, and the thread revived BEFORE that run starts, so the reconciler's
// sweep cannot mark the queued row undelivered in between.
func TestSendMessage_RunThatClosesBeforeItsWakeGetsARunStarted(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	threadStatusAtStart := db.ThreadStatus(-1)
	temporal := &closingRunTemporalClient{
		closeOnWake: true,
		onClose: func() {
			now := time.Now().UTC()
			_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, db.ThreadStatusCompleted, &now)
			require.NoError(t, err)
		},
	}
	temporal.onStart = func() {
		thread, err := store.GetThread(ctx, repo.ORM(), fx.rootThreadID)
		require.NoError(t, err)
		threadStatusAtStart = thread.Status
	}

	resp, err := lateMessageService(repo, temporal).SendMessage(ctx, sendMessageRequest(t, fx.chatID, "and one more thing"))
	require.NoError(t, err)

	started := temporal.runsStarted()
	require.Len(t, started, 1,
		"STRANDED: the run closed before it could be woken and no run was started for the message")
	assert.Equal(t, fx.chatID, started[0].options.ID, "the chat's own workflow ID, so it replaces the closed run")
	assert.Equal(t, fx.rootThreadID, started[0].input.ExecContext.Thread, "on the thread the message was queued to")
	require.NotNil(t, started[0].input.Resume)
	assert.True(t, started[0].input.Resume.RecoveryOnly, "recovery-only startup must execute graph setup before its loop")
	assert.True(t, started[0].input.Resume.ResumeAllStopped, "the root message also resumes unfinished siblings")
	assert.Equal(t, "run-new", resp.Msg.RunId)
	assert.True(t, resp.Msg.Queued, "the row is still queued; the new run's first turn drains it")
	assert.Equal(t, db.ThreadStatusRunning, threadStatusAtStart,
		"the thread must be revived before the run starts, or the sweep can mark the row undelivered in between")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "queued once, for the new run's first call_llm — not also written to history")
	assert.Equal(t, "and one more thing", queued[0].Body)
	assert.Zero(t, countOf(transcriptBodies(t, ctx, repo, fx.chatID), "and one more thing"))
}

// The control: the doorbell reached the run, which will therefore read the
// message (the run gives a late wake a turn), so no second run is started over
// it.
func TestSendMessage_RunThatTakesItsWakeGetsNoSecondRun(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &closingRunTemporalClient{}

	_, err := lateMessageService(repo, temporal).SendMessage(ctx, sendMessageRequest(t, fx.chatID, "steer"))
	require.NoError(t, err)
	assert.Empty(t, temporal.runsStarted())
	assert.Equal(t, 1, temporal.wakes)
}

// A doorbell that fails while the run is still open is a transient failure,
// not a closed run: starting a run then would terminate the live one
// (TERMINATE_EXISTING). It is rung once more instead.
func TestSendMessage_TransientWakeFailureOnAnOpenRunRetriesTheWake(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &closingRunTemporalClient{wakeErr: serviceerror.NewUnavailable("frontend restarting")}

	_, err := lateMessageService(repo, temporal).SendMessage(ctx, sendMessageRequest(t, fx.chatID, "steer"))
	require.NoError(t, err)
	assert.Empty(t, temporal.runsStarted(), "a live run must not be replaced")
	assert.Equal(t, 2, temporal.wakes, "the doorbell is rung again")
}

// The queued path through the same window: the composer queues into the
// chat's main thread while its run is open, and the run closes — stamping the
// thread terminal — before the doorbell. The row would sit queued until the
// reconciler marked it undelivered. A run must be started that drains it, and
// the thread revived FIRST, so the sweep never sees a terminal thread with
// mail in it while that run is on its way.
func TestSendAgentMessage_RunThatClosesBeforeItsWakeGetsARunStarted(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	threadStatusAtStart := db.ThreadStatus(-1)
	temporal := &closingRunTemporalClient{
		closeOnWake: true,
		onClose: func() {
			now := time.Now().UTC()
			_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, db.ThreadStatusCompleted, &now)
			require.NoError(t, err)
		},
		lastInputs: map[string]interface{}{
			"model":              map[string]interface{}{"id": "mock"},
			v2.InputKeyLaunchRun: true,
		},
	}
	// What the chat was running on, as its selection records it: the closed
	// run is never asked (it would be replayed to answer).
	seedSelection(t, ctx, repo, fx.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal.onStart = func() {
		thread, err := store.GetThread(ctx, repo.ORM(), fx.rootThreadID)
		require.NoError(t, err)
		threadStatusAtStart = thread.Status
	}

	resp, err := lateMessageService(repo, temporal).SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.rootThreadID,
		Message:  "queued as it finished",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success, resp.Msg.Message)

	started := temporal.runsStarted()
	require.Len(t, started, 1, "STRANDED: the row was left queued for a run that had closed, and no run started")
	assert.Equal(t, fx.rootThreadID, started[0].input.ExecContext.Thread)
	assert.Equal(t, map[string]interface{}{"id": "mock"}, started[0].input.Inputs["model"], "the inputs the closed run was running on (the chat's selection)")
	assert.NotContains(t, started[0].input.Inputs, v2.InputKeyLaunchRun, "a run a person's message started is not the launch run")
	assert.Equal(t, db.ThreadStatusRunning, threadStatusAtStart,
		"the thread must be revived before the run starts, or the sweep can mark the row undelivered in between")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "the row stays queued for the new run's first call_llm to drain")
	assert.Equal(t, "queued as it finished", queued[0].Body)
}

// The composer routes a send to its queue for as long as it shows the run as
// working, and at the instant a run finishes it still does. On the browser
// check, a send 0 ms after the reply ended went to SendAgentMessage, which
// refused it ("This agent has already finished") and left it in the composer
// for the user to send a second time. A message to the chat's MAIN thread
// after its run ended is a message to the chat, and gets what SendMessage
// gives one: a run started to answer it, the run the ended one would have
// continued as.
func TestSendAgentMessage_EndedMainRunGetsARunStarted(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		runStatus    db.WorkflowStatus
		threadStatus db.ThreadStatus
		// stillOpen is a run Temporal has not closed yet.
		stillOpen bool
	}{
		{name: "completed run, thread stamped completed", runStatus: db.Completed(), threadStatus: db.ThreadStatusCompleted},
		// The live-DB shape: the thread row never moved, only the run's did.
		{name: "completed run, thread still reads running", runStatus: db.Completed(), threadStatus: db.ThreadStatusRunning},
		// Stopped by the user and still stopping. A stopping run exits without
		// reading its doorbell, so the run is started without ringing it.
		{name: "cancelled run that is still stopping", runStatus: db.Cancelled(), threadStatus: db.ThreadStatusCancelled, stillOpen: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", tc.runStatus)
			if tc.threadStatus != db.ThreadStatusRunning {
				now := time.Now().UTC()
				_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, tc.threadStatus, &now)
				require.NoError(t, err)
			}
			threadStatusAtStart := db.ThreadStatus(-1)
			temporal := &closingRunTemporalClient{
				closed: !tc.stillOpen,
				lastInputs: map[string]interface{}{
					"model":              map[string]interface{}{"id": "mock"},
					v2.InputKeyLaunchRun: true,
				},
			}
			seedSelection(t, ctx, repo, fx.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
			temporal.onStart = func() {
				thread, err := store.GetThread(ctx, repo.ORM(), fx.rootThreadID)
				require.NoError(t, err)
				threadStatusAtStart = thread.Status
			}

			resp, err := lateMessageService(repo, temporal).SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
				ChatId:   fx.chatID,
				ThreadId: fx.rootThreadID,
				Message:  "sent as the reply ended",
			}))
			require.NoError(t, err)
			require.True(t, resp.Msg.Success,
				"SENT TWICE: refused, so the message stays in the composer until the user sends it again: %s", resp.Msg.Message)

			started := temporal.runsStarted()
			require.Len(t, started, 1, "no run was started for the message")
			assert.Equal(t, fx.chatID, started[0].options.ID, "the chat's own workflow ID")
			assert.Equal(t, fx.rootThreadID, started[0].input.ExecContext.Thread)
			require.NotNil(t, started[0].input.Resume)
			assert.True(t, started[0].input.Resume.RecoveryOnly, "recovery-only startup must execute graph setup before its loop")
			assert.True(t, started[0].input.Resume.ResumeAllStopped, "the root message also resumes unfinished siblings")
			assert.Equal(t, map[string]interface{}{"id": "mock"}, started[0].input.Inputs["model"], "the inputs the ended run was running on (the chat's selection)")
			assert.NotContains(t, started[0].input.Inputs, v2.InputKeyLaunchRun, "a run a person's message started is not the launch run")
			assert.Equal(t, db.ThreadStatusRunning, threadStatusAtStart,
				"the thread must be revived before the run starts, or the sweep can mark the row undelivered in between")
			if tc.stillOpen {
				assert.Zero(t, temporal.wakes, "a stopping run never reads its doorbell; ringing it instead would strand the row")
			}

			queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
			require.NoError(t, err)
			require.Len(t, queued, 1, "queued once, for the new run's first call_llm to drain")
			assert.Equal(t, "sent as the reply ended", queued[0].Body)
		})
	}
}

// The control for a completed run: Temporal has not closed it yet, so it is
// inside its end-of-run check, which reads the doorbell and continues as a
// fresh run for it (late_wake.go). Starting a second run would terminate it
// (TERMINATE_EXISTING), so the row is queued and the doorbell rung, as for a
// live run.
func TestSendAgentMessage_CompletedMainRunStillFinishingTakesTheWake(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	now := time.Now().UTC()
	_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, db.ThreadStatusCompleted, &now)
	require.NoError(t, err)
	temporal := &closingRunTemporalClient{lastInputs: map[string]interface{}{"model": map[string]interface{}{"id": "mock"}}}

	resp, err := lateMessageService(repo, temporal).SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.rootThreadID, Message: "sent as it finishes",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success, resp.Msg.Message)
	assert.Empty(t, temporal.runsStarted(), "a run that will read the wake must not be replaced")
	assert.Equal(t, 1, temporal.wakes)
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
}

// A failed run is not started over from here. SendMessage is what recovers a
// failed run — it resumes it where it stopped — and a fresh run from graph
// entry would bypass that, so the queue still refuses and the composer keeps
// the text for a normal send.
func TestSendAgentMessage_FailedMainRunIsStillRefused(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Failed())
	now := time.Now().UTC()
	_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, db.ThreadStatusFailed, &now)
	require.NoError(t, err)
	temporal := &closingRunTemporalClient{closed: true, lastInputs: map[string]interface{}{"model": map[string]interface{}{"id": "mock"}}}

	resp, err := lateMessageService(repo, temporal).SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.rootThreadID, Message: "after a failure",
	}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.Success)
	assert.Empty(t, temporal.runsStarted())
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued, "nothing is left queued behind a refusal")
}

// If no run can be started for the message, the receipt must not promise
// one: the row is withdrawn and the user told to send it as a message (the
// composer keeps the text on a refusal).
func TestSendAgentMessage_RunThatClosesAndCannotBeRestartedIsRefusedHonestly(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &closingRunTemporalClient{closeOnWake: true, startErr: errors.New("temporal unavailable")}

	resp, err := lateMessageService(repo, temporal).SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.rootThreadID, Message: "queued as it finished",
	}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.Success)
	assert.Contains(t, resp.Msg.Message, "Send it as a normal message")
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued, "nothing is left queued behind a refusal")
	assert.Empty(t, temporal.runsStarted())
}

// overtakenLock is the run-control lock of a send that waited for it while
// another send started a run: overtake runs before the lock is had for the
// at-th time.
type overtakenLock struct {
	runs.RunControlLocks
	at, taken int
	overtake  func()
}

func (l *overtakenLock) LockChatRunControl(ctx context.Context, chatID string) (func(), error) {
	if l.taken++; l.taken == l.at {
		l.overtake()
	}
	return l.RunControlLocks.LockChatRunControl(ctx, chatID)
}

// Two messages reach a chat whose run has ended. The queued one finds no run
// and waits for the run-control lock, while the other starts one. Starting a
// second run would terminate that one (TERMINATE_EXISTING) with its work half
// done, so the queued message wakes it instead. A run that is over by then
// reads nothing more, so one is started, as for any ended run. So is one for a
// run that was stopped and is exiting, which only Temporal can say: until a run
// has written its own status, its row holds how the run before it ended.
func TestSendAgentMessage_ARunStartedMeanwhileIsNotReplaced(t *testing.T) {
	t.Parallel()

	const otherRun, message = "run-of-the-other-message", "and this too"
	for _, tc := range []struct {
		name      string
		ended     db.WorkflowStatus
		otherOver bool
		// otherStatus is what the row says of the other run, zero when that
		// run has not written it yet.
		otherStatus   db.WorkflowStatus
		otherStopping bool
		describeErr   error
	}{
		{name: "after a completed run, its row not written yet", ended: db.Completed()},
		{name: "after a run the user stopped, its row not written yet", ended: db.Cancelled()},
		{name: "after a completed run", ended: db.Completed(), otherStatus: db.Active()},
		{name: "after a run the user stopped", ended: db.Cancelled(), otherStatus: db.Active()},
		{name: "after a completed run, and it is over too", ended: db.Completed(), otherOver: true, otherStatus: db.Completed()},
		{name: "after a run the user stopped, and it is over too", ended: db.Cancelled(), otherOver: true, otherStatus: db.Completed()},
		{name: "intervening run paused", ended: db.Completed(), otherStatus: db.Paused()},
		{name: "intervening run paused after cancellation", ended: db.Cancelled(), otherStatus: db.Paused()},
		{name: "intervening run cancelled while still open", ended: db.Completed(), otherStatus: db.Cancelled(), otherStopping: true},
		{name: "intervening run cancelled after cancellation", ended: db.Cancelled(), otherStatus: db.Cancelled(), otherStopping: true},
		{name: "intervening run exiting, its row not written yet", ended: db.Completed(), otherStopping: true},
		{name: "intervening run exiting, its row active", ended: db.Cancelled(), otherStatus: db.Active(), otherStopping: true},
		{name: "intervening run paused, then exiting", ended: db.Completed(), otherStatus: db.Paused(), otherStopping: true},
		{name: "Temporal cannot say whether it is exiting", ended: db.Cancelled(), describeErr: errors.New("temporal unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", tc.ended)
			seedSelection(t, ctx, repo, fx.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
			temporal := &closingRunTemporalClient{closed: true}
			svc := lateMessageService(repo, temporal)
			// The send takes the lock to settle a compaction, to queue the
			// message, to resume a paused run, and last to start the run.
			const startsTheRun = 4
			lock := &overtakenLock{RunControlLocks: locks.NewFromORM(repo.ORM()), at: startsTheRun}
			var resumeLog []string
			pause := &orderedPauseController{log: &resumeLog}
			svc.runs = runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: lock, Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: pause, Waits: nil})
			wakesBefore := 0
			lock.overtake = func() {
				temporal.mu.Lock()
				temporal.runID, temporal.closed = otherRun, tc.otherOver
				temporal.stopping, temporal.describeErr = tc.otherStopping, tc.describeErr
				wakesBefore = temporal.wakes
				temporal.mu.Unlock()
				svc.runs.RecordRun(ctx, fx.chatID, fx.chatID, otherRun)
				if tc.otherStatus != (db.WorkflowStatus{}) {
					require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.rootThreadID, tc.otherStatus))
				}
			}

			resp, err := svc.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
				ChatId: fx.chatID, ThreadId: fx.rootThreadID, Message: message,
			}))
			require.NoError(t, err)
			require.Equal(t, startsTheRun, lock.taken, "the other run started just before the last lock")
			require.True(t, resp.Msg.Success, resp.Msg.Message)
			if tc.otherStopping {
				require.Equal(t, []string{otherRun}, temporal.terminated, "the cancelled run cannot read a doorbell and needs a successor")
			} else {
				require.Empty(t, temporal.terminated, "the run the other message started was terminated at its work")
			}
			if tc.otherOver || tc.otherStopping {
				require.Len(t, temporal.runsStarted(), 1, "nothing would read the message")
			} else {
				require.Empty(t, temporal.runsStarted())
				require.Equal(t, wakesBefore+1, temporal.wakes, "the other run is told about this message")
			}
			if tc.otherStatus == db.Paused() && !tc.otherStopping {
				require.Equal(t, []string{fx.rootThreadID}, pause.resumed, "the doorbell cannot open the pause gate")
				root, err := store.LoadWorkflow(ctx, repo.ORM(), fx.rootThreadID)
				require.NoError(t, err)
				require.Equal(t, db.Active(), root.Status)
			} else {
				require.Empty(t, pause.resumed)
			}

			// The run reads its mailbox at each turn: the message is there once.
			require.Zero(t, countOf(transcriptBodies(t, ctx, repo, fx.chatID), message))
			drainThreadMailbox(t, repo, fx.chatID, fx.rootThreadID)
			drainThreadMailbox(t, repo, fx.chatID, fx.rootThreadID)
			require.Equal(t, 1, countOf(transcriptBodies(t, ctx, repo, fx.chatID), message))
		})
	}
}
