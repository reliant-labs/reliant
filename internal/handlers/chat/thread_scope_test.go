package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// A thread a request names is one of the chat's own (thread_scope.go).

// firstReadOwn answers the first read of thread as if it were chatID's, and
// every later one truthfully, so a test reaches what checks it again.
type firstReadOwn struct {
	catalogpin.Repo
	chatID, thread string
	answered       bool
}

func (r *firstReadOwn) GetThread(ctx context.Context, id string) (*db.Thread, error) {
	thread, err := r.Repo.GetThread(ctx, id)
	if err == nil && id == r.thread && !r.answered {
		r.answered = true
		own := *thread
		own.ChatID = r.chatID
		return &own, nil
	}
	return thread, err
}

// scopeRun is the state of the chat's run a send finds.
type scopeRun struct {
	name     string
	status   db.WorkflowStatus
	temporal func() client.Client
	question bool
}

func scopeRuns() []scopeRun {
	known := func(status enums.WorkflowExecutionStatus) func() client.Client {
		return func() client.Client {
			return &inputCapturingTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: status}}
		}
	}
	return []scopeRun{
		{name: "completed", status: db.Completed(), temporal: known(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)},
		{name: "failed", status: db.Failed(), temporal: known(enums.WORKFLOW_EXECUTION_STATUS_FAILED)},
		{name: "failed on a question", status: db.Failed(), temporal: known(enums.WORKFLOW_EXECUTION_STATUS_FAILED), question: true},
		{name: "lost by Temporal", status: db.Active(), temporal: func() client.Client { return &inputCapturingTemporalClient{} }},
		{name: "live, cannot say who reads", status: db.Active(), temporal: func() client.Client { return &closingRunTemporalClient{} }},
		{name: "closes before the wake", status: db.Active(), temporal: func() client.Client { return &closingRunTemporalClient{closeOnWake: true} }},
	}
}

func startsOf(c client.Client) []v2.WorkflowInput {
	switch c := c.(type) {
	case *inputCapturingTemporalClient:
		return c.inputs
	case *closingRunTemporalClient:
		var inputs []v2.WorkflowInput
		for _, run := range c.runsStarted() {
			inputs = append(inputs, run.input)
		}
		return inputs
	}
	return nil
}

func scopeService(repo *db.TestDB, temporal client.Client, pause *questionSignalPause) *Service {
	svc := lateMessageService(repo, &closingRunTemporalClient{}).withTemporal(temporal)
	svc.deps.LastRequests = store.NewThreadRequestSnapshotExtStore(repo.ORM())
	svc.runs = runs.New(runs.Deps{
		Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo),
		Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: pause, Waits: nil,
	})
	svc.threads = threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
		Chats: nil, Signaler: nil, ToolCanceler: nil})
	return svc
}

// threadWithWindow is a node thread of chatID that can be written to.
func threadWithWindow(t *testing.T, ctx context.Context, repo *db.TestDB, chatID, name string) string {
	t.Helper()
	id := addNodeThread(t, ctx, repo, chatID, name)
	_, err := store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: chatID + ":" + id + ":0", ThreadID: id, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	return id
}

func requireThreadUntouched(t *testing.T, repo *db.TestDB, thread string) {
	t.Helper()
	var queued, saved int
	require.NoError(t, repo.ORM().QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM agent_messages WHERE to_thread_id = $1), (SELECT count(*) FROM messages WHERE thread_id = $1)`, thread).Scan(&queued, &saved))
	assert.Zero(t, queued, "nothing is queued on the thread")
	assert.Zero(t, saved, "nothing is saved to the thread")
}

// Whatever the chat's run is doing, a send naming another chat's thread is
// answered as a chat that does not exist, writes nothing and starts nothing;
// and the paths that write to the thread or start a run on it check it for
// themselves.
func TestSendMessage_TargetThreadIsTheChatsOwn(t *testing.T) {
	t.Parallel()
	for _, run := range scopeRuns() {
		for _, second := range []bool{false, true} {
			name := run.name + "/at the door"
			if second {
				name = run.name + "/where it is used"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				repo, cleanup := db.SetupTestDB(t)
				t.Cleanup(cleanup)
				ctx, fx := setupAbsorbFixture(t, repo, "test-user", run.status)
				otherCtx, other := setupAbsorbFixture(t, repo, "someone-else", db.Active())
				foreign := threadWithWindow(t, otherCtx, repo, other.chatID, "helper")
				questionID := uuid.NewString()
				if run.question {
					require.NoError(t, questions.NewFromRepo(repo).CreateQuestion(ctx, &db.Question{
						ID: questionID, ChatID: fx.chatID, WorkflowID: fx.rootThreadID, TemporalWorkflowID: fx.rootThreadID,
						ThreadID: foreign, StepID: "execute_tools", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
					}))
				}
				temporal, pause := run.temporal(), &questionSignalPause{}
				svc := scopeService(repo, temporal, pause)
				if second {
					svc.deps.Repo = &firstReadOwn{Repo: svc.deps.Repo.(catalogpin.Repo), chatID: fx.chatID, thread: foreign}
				}

				target := " " + foreign + " "
				req := sendMessageRequest(t, fx.chatID, "hello")
				req.Msg.TargetThread = &target
				_, err := svc.SendMessage(ctx, req)
				require.Error(t, err)
				assert.ErrorIs(t, err, core.ErrChatNotFound)
				assert.Equal(t, connect.CodeNotFound, connect.CodeOf(svcerr.Wrap(err)))

				requireThreadUntouched(t, repo, foreign)
				assert.Empty(t, transcriptBodies(t, ctx, repo, fx.chatID), "nothing is saved to the chat either")
				assert.Empty(t, startsOf(temporal), "no run is started")
				assert.Empty(t, pause.signals, "no question is answered")
				assert.Zero(t, pause.interruptResumes, "no run is resumed")
				if run.question {
					q, err := rowreads.Of(repo).GetQuestionByID(ctx, questionID)
					require.NoError(t, err)
					assert.Equal(t, db.QuestionStatusPending, q.Status)
				}
			})
		}
	}
}

// The refusal says no more than the one for a chat that does not exist.
func TestSendMessage_AnotherChatsThreadReadsAsAnUnknownChat(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	otherCtx, other := setupAbsorbFixture(t, repo, "someone-else", db.Active())
	foreign := threadWithWindow(t, otherCtx, repo, other.chatID, "helper")
	svc := scopeService(repo, &inputCapturingTemporalClient{}, nil)

	_, err := svc.deps.Repo.SetChatQueuedForMachine(ctx, fx.chatID, true)
	require.NoError(t, err)

	req := sendMessageRequest(t, fx.chatID, "hello")
	req.Msg.TargetThread = &foreign
	_, foreignErr := svc.SendMessage(ctx, req)
	require.Error(t, foreignErr)
	var queued bool
	require.NoError(t, repo.ORM().QueryRow(ctx, `SELECT queued_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, fx.chatID).Scan(&queued))
	assert.True(t, queued, "refused before the send touches the chat")
	unknown := uuid.NewString()
	_, unknownErr := svc.SendMessage(ctx, sendMessageRequest(t, unknown, "hello"))
	require.Error(t, unknownErr)

	assert.Equal(t, connect.CodeOf(svcerr.Wrap(unknownErr)), connect.CodeOf(svcerr.Wrap(foreignErr)))
	assert.NotContains(t, foreignErr.Error(), foreign)
	assert.NotContains(t, foreignErr.Error(), other.chatID)
}

// A reply member is held to it as the owner is.
func TestSendMessage_AMembersTargetThreadIsTheChatsOwn(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	otherCtx, other := setupAbsorbFixture(t, f.repo, "someone-else", db.Active())
	foreign := threadWithWindow(t, otherCtx, f.repo, other.chatID, "helper")
	req := f.reply("hi", "")
	req.Msg.TargetThread = &foreign
	_, err := f.service().SendMessage(f.as(collabReply), req)
	assert.ErrorIs(t, err, core.ErrChatNotFound)
	f.requireNothingWritten(t)
	requireThreadUntouched(t, f.repo, foreign)
}

// A thread of the chat, a sub-agent's included, still takes the send, spaces
// around its id or not, and a run started for it runs on it.
func TestSendMessage_AThreadOfTheChatStillTakesTheSend(t *testing.T) {
	t.Parallel()
	for _, run := range scopeRuns() {
		if run.question {
			continue // covered by TestSendMessage_FailedRunAnswersTheTargetThreadsQuestion
		}
		t.Run(run.name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", run.status)
			helper := addSpawnedThread(t, ctx, repo, fx.chatID, "helper", fx.rootThreadID, db.ThreadStatusRunning)
			_, err := store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: fx.chatID + ":" + helper + ":0", ThreadID: helper, CreatedAt: time.Now().UTC()})
			require.NoError(t, err)
			temporal, pause := run.temporal(), &questionSignalPause{}

			target := " " + helper + " "
			req := sendMessageRequest(t, fx.chatID, "for the helper")
			req.Msg.TargetThread = &target
			_, err = scopeService(repo, temporal, pause).SendMessage(ctx, req)
			require.NoError(t, err)

			var there int
			require.NoError(t, repo.ORM().QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_messages WHERE to_thread_id = $1 AND body = 'for the helper') +
				(SELECT count(*) FROM messages m JOIN message_content_blocks b ON b.message_id = m.id WHERE m.thread_id = $1 AND b.content = 'for the helper')`, helper).Scan(&there))
			assert.Equal(t, 1, there, "the message is on the thread it named")
			for _, input := range startsOf(temporal) {
				assert.Equal(t, helper, input.ExecContext.Thread)
			}
		})
	}
}

// A node of the live run is named by its node, not a thread id.
func TestSendMessage_ANodeNameStillNamesItsAgent(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	implement := addNodeThread(t, ctx, repo, fx.chatID, "implement")
	temporal := &agentLoopTemporal{listeners: []v2.AgentLoopThread{{Thread: implement, Node: "implement.agent_loop"}}}
	node := " implement "
	req := sendMessageRequest(t, fx.chatID, "to the node")
	req.Msg.TargetThread = &node
	_, err := routedService(repo, temporal).SendMessage(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"to the node"}, queuedBodies(t, ctx, repo, implement))
}

// A branched chat's thread has its parent in the chat it was branched from.
// The branch takes sends on it; the parent is still not one of its threads.
func TestSendMessage_ABranchTakesSendsOnItsOwnThreadOnly(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	_, source := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	ctx, branch := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	_, err := repo.ORM().Exec(ctx, `UPDATE threads SET parent_thread_id = $1 WHERE id = $2`, source.rootThreadID, branch.rootThreadID)
	require.NoError(t, err)
	_, err = repo.ORM().Exec(ctx, `UPDATE context_windows SET parent_context_window_id = (SELECT id FROM context_windows WHERE thread_id = $1) WHERE thread_id = $2`, source.rootThreadID, branch.rootThreadID)
	require.NoError(t, err)
	temporal := &inputCapturingTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}}
	svc := scopeService(repo, temporal, nil)

	req := sendMessageRequest(t, branch.chatID, "in the branch")
	req.Msg.TargetThread = &branch.rootThreadID
	_, err = svc.SendMessage(ctx, req)
	require.NoError(t, err)
	require.Len(t, temporal.inputs, 1)
	assert.Equal(t, branch.rootThreadID, temporal.inputs[0].ExecContext.Thread)

	req = sendMessageRequest(t, branch.chatID, "to the source")
	req.Msg.TargetThread = &source.rootThreadID
	_, err = svc.SendMessage(ctx, req)
	assert.ErrorIs(t, err, core.ErrChatNotFound)
	requireThreadUntouched(t, repo, source.rootThreadID)
}

// Every run of a chat starts on a thread of the chat, or not at all.
func TestStartChatRun_OnlyOnAThreadOfTheChat(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	_, other := setupAbsorbFixture(t, repo, "someone-else", db.Active())
	temporal := &inputCapturingTemporalClient{}
	svc := scopeService(repo, temporal, nil)
	start := func(thread string) error {
		_, err := svc.startChatRun(ctx, svc.newRunOptions(fx.chatID), v2.WorkflowInput{ChatID: fx.chatID, ExecContext: &v2.ExecutionContext{ChatID: fx.chatID, Thread: thread}})
		return err
	}
	assert.ErrorIs(t, start(other.rootThreadID), core.ErrChatNotFound)
	assert.Empty(t, temporal.inputs)
	require.NoError(t, start(fx.rootThreadID))
	assert.Len(t, temporal.inputs, 1)
}

// CompactChat and BranchChat work on a thread of the chat.
func TestCompactAndBranch_ThreadIsTheChatsOwn(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	otherCtx, other := setupAbsorbFixture(t, repo, "someone-else", db.Active())
	foreign := threadWithWindow(t, otherCtx, repo, other.chatID, "helper")
	stray, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, foreign, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "stray", nil, nil, nil)
	require.NoError(t, err)
	temporal := &inputCapturingTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}}
	svc := scopeService(repo, temporal, nil)
	compact := func() error {
		_, err := svc.CompactChat(ctx, connect.NewRequest(&reliantv1.CompactChatRequest{ChatId: fx.chatID, ThreadId: foreign}))
		return err
	}
	assert.ErrorIs(t, compact(), core.ErrChatNotFound)
	_, err = svc.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: fx.chatID, MessageId: stray.ID}))
	assert.ErrorIs(t, err, core.ErrChatNotFound)

	require.NoError(t, store.PutThreadRequestSnapshot(ctx, repo.ORM(), foreign, "{}", time.Now()))
	svc.deps.Repo = &firstReadOwn{Repo: svc.deps.Repo.(catalogpin.Repo), chatID: fx.chatID, thread: foreign}
	assert.True(t, svcerr.IsNotFound(compact()), "the start checks it again")
	assert.Empty(t, temporal.inputs)
}

// A branch shows the history it inherits while both chats have one owner.
// Every way of listing it is refused otherwise, a fork of the chat's beside
// its main thread included.
func TestListMessages_InheritedHistoryIsWithinOneOwner(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, source := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	said, err := messagewrite.Over(repo).SaveMessageToThread(ctx, source.chatID, source.rootThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "inherited", nil, nil, nil)
	require.NoError(t, err)
	svc := scopeService(repo, &inputCapturingTemporalClient{}, nil)
	resp, err := newBranchTestService(repo, svc.deps.Repo).BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: source.chatID, MessageId: said.ID}))
	require.NoError(t, err)
	branch := resp.Msg.Chat.Id
	_, beside := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	_, err = repo.ORM().Exec(ctx, `UPDATE context_windows SET fork_at_message_id = $1, parent_context_window_id = $2 WHERE thread_id = $3`, said.ID, said.ContextWindowID, threadWithWindow(t, ctx, repo, beside.chatID, "fork"))
	require.NoError(t, err)

	recent := int32(50)
	lists := map[string]*reliantv1.ListMessagesRequest{
		"whole":  {ChatId: branch},
		"recent": {ChatId: branch, Recent: &recent},
		"thread": {ChatId: branch, ThreadId: &branch},
		"beside": {ChatId: beside.chatID},
	}
	for name, req := range lists {
		got, err := svc.ListMessages(ctx, connect.NewRequest(req))
		require.NoError(t, err, name)
		assert.Contains(t, got.Msg.String(), "inherited", name)
	}
	_, err = repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, source.chatID)
	require.NoError(t, err)
	for name, req := range lists {
		_, err := svc.ListMessages(ctx, connect.NewRequest(req))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(svcerr.Wrap(err)), "%s: %v", name, err)
	}
}
