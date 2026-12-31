// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/providerbackoff/providerbackofftest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/signaltest"
	"github.com/reliant-labs/reliant/internal/workflow"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// Another run's message (send_to_run) takes a person's send path and is not a
// person's message: chat_send_from_run.go.

// fromAnotherRun is the context DeliverToRun sends under.
func fromAnotherRun(t *testing.T, ctx context.Context, repo *db.TestDB) context.Context {
	t.Helper()
	_, sender := setupAbsorbFixture(t, repo, "test-user", db.Active())
	return db.WithMessageOrigin(ctx, db.MessageOrigin{
		ThreadID: sender.rootThreadID, Kind: core.AgentMessageKindRunMessage,
	})
}

func capacityWakes(signals []signaltest.Signal) int {
	n := 0
	for _, s := range signals {
		if s.Name == v2.CapacityWakeSignalName {
			n++
		}
	}
	return n
}

// unresumablePause is a paused run that is gone from Temporal.
type unresumablePause struct{ succeedingPauseController }

func (unresumablePause) ResumeWorkflow(context.Context, string, string, map[string]interface{}) error {
	return workflow.ErrWorkflowNotFound
}

// goneRunTemporal has no execution of the chat's run, and counts the runs
// started.
type goneRunTemporal struct {
	wakeTestTemporalClient
	started int
}

func (c *goneRunTemporal) ExecuteWorkflow(ctx context.Context, o client.StartWorkflowOptions, w interface{}, args ...interface{}) (client.WorkflowRun, error) {
	c.started++
	return c.wakeTestTemporalClient.ExecuteWorkflow(ctx, o, w, args...)
}

func assertNothingKept(t *testing.T, ctx context.Context, repo *db.TestDB, fx absorbFixture, body string) {
	t.Helper()
	assert.Empty(t, queuedBodies(t, ctx, repo, fx.rootThreadID), "nothing stays queued for a run that will not read it")
	assert.Empty(t, only(transcriptBodies(t, ctx, repo, fx.chatID), body), "nothing is written to the transcript")
}

// The doorbell's FromUser is what ends an ask_user wait and resumes the chat's
// stopped sub-agents, so only a person's message may set it.
func TestSendMessage_FromAnotherRunIsNotAPersonsInput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status        db.WorkflowStatus
		fromRun       bool
		wantFromUser  bool
		wantWholeChat int
	}{
		"running, another run": {status: db.Active(), fromRun: true},
		"running, a person":    {status: db.Active(), wantFromUser: true},
		"paused, another run":  {status: db.Paused(), fromRun: true},
		"paused, a person":     {status: db.Paused(), wantFromUser: true, wantWholeChat: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", tc.status)
			service, temporal := newPausedSendService(repo, succeedingPauseController{})

			sendCtx := ctx
			if tc.fromRun {
				sendCtx = fromAnotherRun(t, ctx, repo)
			}
			_, err := service.SendMessage(sendCtx, sendMessageRequest(t, fx.chatID, "status?"))
			require.NoError(t, err)

			wakes := threadWakeSignals(temporal.signals)
			require.Len(t, wakes, 1, "the thread is woken either way")
			sig, ok := wakes[0].Arg.(v2.ThreadWakeSignal)
			require.True(t, ok)
			assert.Equal(t, fx.rootThreadID, sig.Thread)
			assert.Equal(t, tc.wantFromUser, sig.FromUser)
			assert.Equal(t, tc.fromRun, sig.KeepsRunIdentity, "a run woken at its end stays an automation's unless a person wrote")
			assert.Equal(t, tc.wantWholeChat, capacityWakes(temporal.signals), "only a person's message resumes the whole chat")

			root, err := store.NewWorkflowExtStore(repo.ORM()).LoadWorkflow(ctx, fx.rootThreadID)
			require.NoError(t, err)
			assert.Equal(t, db.Active(), root.Status, "a paused run goes on for either")
		})
	}
}

// A run that ended is not started, restarted or recovered for it.
func TestSendMessage_FromAnotherRunNeverStartsAnEndedRun(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]db.WorkflowStatus{
		"completed": db.Completed(), "cancelled": db.Cancelled(), "failed": db.Failed(),
		// Running to the database, gone from Temporal.
		"lost": db.Active(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", status)
			service, _ := newPausedSendService(repo, succeedingPauseController{})
			temporal := &goneRunTemporal{}
			service.withTemporal(temporal)
			service.runs = runsOver(t, repo, temporal, succeedingPauseController{})

			_, err := service.SendMessage(fromAnotherRun(t, ctx, repo), sendMessageRequest(t, fx.chatID, "anyone?"))
			require.ErrorIs(t, err, core.ErrRunNotLive)
			assert.Zero(t, temporal.started)
			assertNothingKept(t, ctx, repo, fx, "anyone?")

			_, err = service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "go on"))
			require.NoError(t, err)
			assert.Equal(t, 1, temporal.started, "a person's message still does")
		})
	}
}

func TestSendMessage_FromAnotherRunIsTakenBackFromAPausedRunThatIsGone(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Paused())
	service, _ := newPausedSendService(repo, unresumablePause{})
	temporal := &goneRunTemporal{}
	service.withTemporal(temporal)
	service.runs = runsOver(t, repo, temporal, unresumablePause{})

	_, err := service.SendMessage(fromAnotherRun(t, ctx, repo), sendMessageRequest(t, fx.chatID, "anyone?"))
	require.ErrorIs(t, err, core.ErrRunNotLive)
	assert.Zero(t, temporal.started)
	assertNothingKept(t, ctx, repo, fx, "anyone?")
}

// readThenFailPause is a paused run that goes on and reads its mailbox while
// the resume that was asked for it reports err.
type readThenFailPause struct {
	succeedingPauseController
	read func()
	err  error
}

func (p readThenFailPause) ResumeWorkflow(context.Context, string, string, map[string]interface{}) error {
	p.read()
	return p.err
}

func TestSendMessage_FromAnotherRunReadByAPausedRunWhoseResumeFailedIsDelivered(t *testing.T) {
	t.Parallel()
	for name, resumeErr := range map[string]error{"the resume errs": context.DeadlineExceeded, "the run is reported gone": workflow.ErrWorkflowNotFound} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Paused())
			pause := readThenFailPause{err: resumeErr, read: func() { markQueuedRead(t, ctx, repo, fx) }}
			service, _ := newPausedSendService(repo, pause)
			temporal := &goneRunTemporal{}
			service.withTemporal(temporal)
			service.runs = runsOver(t, repo, temporal, pause)

			resp, err := service.SendMessage(fromAnotherRun(t, ctx, repo), sendMessageRequest(t, fx.chatID, "anyone?"))
			require.NoError(t, err, "a sender told it was not delivered would send it twice")
			assert.NotEmpty(t, resp.Msg.MessageId)
			assert.Zero(t, temporal.started)
		})
	}
}

func markQueuedRead(t *testing.T, ctx context.Context, repo *db.TestDB, fx absorbFixture) {
	t.Helper()
	rows, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = store.MarkAgentMessagesDelivered(ctx, repo.ORM(), []string{rows[0].ID}, time.Now().UTC(), "")
	require.NoError(t, err)
}

// The question a run died waiting on is its user's to answer.
func TestSendMessage_FromAnotherRunDoesNotAnswerAFailedRunsQuestion(t *testing.T) {
	t.Parallel()
	repo, ctx, fx, service, pause, questionID := setupFailedRunWithQuestion(t, func(fx absorbFixture) string { return fx.rootThreadID })

	_, err := service.SendMessage(fromAnotherRun(t, ctx, repo), sendMessageRequest(t, fx.chatID, "go with the minimal one"))
	require.ErrorIs(t, err, core.ErrRunNotLive)

	assert.Empty(t, pause.signals)
	assert.Zero(t, pause.interruptResumes)
	q, err := rowreads.Of(repo).GetQuestionByID(ctx, questionID)
	require.NoError(t, err)
	assert.Equal(t, db.QuestionStatusPending, q.Status)
	assertNothingKept(t, ctx, repo, fx, "go with the minimal one")
}

// The run closes between the send's check and its doorbell.
func TestSendMessage_FromAnotherRunToARunThatClosesBeforeItsWake(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		onClose       func(t *testing.T, ctx context.Context, repo *db.TestDB, fx absorbFixture)
		wantDelivered bool
	}{
		"unread": {onClose: func(*testing.T, context.Context, *db.TestDB, absorbFixture) {}},
		"marked undelivered by the closing run": {onClose: func(t *testing.T, ctx context.Context, repo *db.TestDB, fx absorbFixture) {
			n, err := store.MarkQueuedAgentMessagesUndeliveredForThread(ctx, repo.ORM(), fx.rootThreadID)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		}},
		"read by its last turn": {wantDelivered: true, onClose: markQueuedRead},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
			temporal := &closingRunTemporalClient{closeOnWake: true, onClose: func() { tc.onClose(t, ctx, repo, fx) }}

			resp, err := signalService(t, repo, lateMessageService(repo, temporal)).SignalRun(fromAnotherRun(t, ctx, repo), connect.NewRequest(&reliantv1.SignalRunRequest{
				RunId:    fx.chatID,
				Messages: []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: "one more thing"}},
			}))
			require.NoError(t, err, "a run that ended is an outcome, not an error")
			assert.Equal(t, tc.wantDelivered, resp.Msg.Delivered)
			assert.Empty(t, temporal.runsStarted())
			assert.Empty(t, queuedBodies(t, ctx, repo, fx.rootThreadID))
		})
	}
}

// A run that cannot say which threads its agents read takes a named thread as
// it is, and a stopped sub-agent's doorbell would resume it.
func TestSendMessage_FromAnotherRunIsRefusedForAStoppedSubAgent(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	service, temporal := newPausedSendService(repo, succeedingPauseController{})
	for id, status := range map[string]db.ThreadStatus{"stopped": db.ThreadStatusFailed, "working": db.ThreadStatusRunning} {
		_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
			ID: fx.chatID + "-" + id, ChatID: fx.chatID, Origin: db.ThreadOriginSpawn, Status: status, CreatedAt: time.Now().UTC(),
		})
		require.NoError(t, err)
	}
	send := func(ctx context.Context, thread string) error {
		req := sendMessageRequest(t, fx.chatID, "carry on")
		req.Msg.TargetThread = &thread
		_, err := service.SendMessage(ctx, req)
		return err
	}

	stopped, working := fx.chatID+"-stopped", fx.chatID+"-working"
	require.ErrorIs(t, send(fromAnotherRun(t, ctx, repo), stopped), core.ErrRunNoListeningAgent)
	assert.Empty(t, temporal.signals)
	assert.Empty(t, queuedBodies(t, ctx, repo, stopped))

	require.NoError(t, send(fromAnotherRun(t, ctx, repo), working))
	assert.Equal(t, []string{"carry on"}, queuedBodies(t, ctx, repo, working))
	require.NoError(t, send(ctx, stopped), "a person's message still resumes it")
}

func runsOver(t *testing.T, repo *db.TestDB, temporal client.Client, pause runs.PauseController) *runs.Service {
	t.Helper()
	return runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: pause, Waits: providerbackofftest.New(t, repo)})
}

func signalService(t *testing.T, repo *db.TestDB, chats *Service) *run.Service {
	t.Helper()
	svc, err := run.New(run.Deps{
		Logger:    slog.Default(),
		Config:    &typedconfig.Config{},
		Repo:      rowreads.WithRepo(repo),
		RunLists:  store.NewRunListExtStore(repo.ORM()),
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		ChatRows:  store.NewChatExtStore(repo.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(repo.ORM()),
		Chats:     chats,
	})
	require.NoError(t, err)
	return svc
}
