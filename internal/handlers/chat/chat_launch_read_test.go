// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// A run started for an existing chat carries what launched the chat. When that
// cannot be read, no run is started as if a person had started the chat; the
// next attempt starts it.

// flakyTriggerReads fails every read of a chat's launch event until ok is set.
func flakyTriggerReads(repo *db.TestDB) (reads *MockTriggerReads, ok *atomic.Bool) {
	ok = &atomic.Bool{}
	events := store.NewTriggerEventExtStore(repo.ORM())
	return &MockTriggerReads{GetTriggerEventByChatIDFunc: func(ctx context.Context, chatID string) (*core.TriggerEvent, error) {
		if !ok.Load() {
			return nil, errors.New("connection reset by peer")
		}
		return events.GetTriggerEventByChatID(ctx, chatID)
	}}, ok
}

// nothingToResume is unresumablePause whose failed run has a history that no
// longer replays.
type nothingToResume struct{ unresumablePause }

func (nothingToResume) ResumeInterruptedWorkflow(context.Context, string, string, map[string]interface{}) (string, error) {
	return "", workflow.ErrReplayDiverged
}

func runsWithPause(repo *db.TestDB, temporal client.Client, pause runs.PauseController) *runs.Service {
	return runs.New(runs.Deps{
		Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo),
		Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: pause, Waits: nil,
	})
}

func requireLaunchedBySchedule(t *testing.T, starts []v2.WorkflowInput) {
	t.Helper()
	require.Len(t, starts, 1, "one run is started")
	require.NotNil(t, starts[0].Trigger)
	assert.Equal(t, string(core.TriggerEventKindSchedule), starts[0].Trigger.Kind, "it carries what launched the chat")
}

func TestSendMessage_UnreadableLaunchEventRefusesTheSendWhole(t *testing.T) {
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	ended := func(status enums.WorkflowExecutionStatus) func() client.Client {
		return func() client.Client {
			return &inputCapturingTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: status}}
		}
	}
	for _, run := range []struct {
		name     string
		status   db.WorkflowStatus
		temporal func() client.Client
	}{
		{"completed", db.Completed(), ended(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)},
		{"failed, no longer replays", db.Failed(), ended(enums.WORKFLOW_EXECUTION_STATUS_FAILED)},
		{"paused, gone when resumed", db.Paused(), func() client.Client { return &closingRunTemporalClient{} }},
		{"lost by Temporal", db.Active(), func() client.Client { return &inputCapturingTemporalClient{} }},
		{"closes before the wake", db.Active(), func() client.Client { return &closingRunTemporalClient{closeOnWake: true} }},
	} {
		for _, clientID := range []string{"", uuid.NewString()} {
			name := run.name + "/named by the client"
			if clientID == "" {
				name = run.name + "/without an id"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				repo, cleanup := db.SetupTestDB(t)
				t.Cleanup(cleanup)
				ctx, fx := setupAbsorbFixture(t, repo, "test-user", run.status)
				launchByTrigger(t, ctx, repo, fx.chatID)
				temporal := run.temporal()
				svc := scopeService(repo, temporal, nil)
				svc.runs = runsWithPause(repo, temporal, nothingToResume{})
				reads, ok := flakyTriggerReads(repo)
				svc.deps.TriggerReads = reads
				_, err := svc.deps.Repo.SetChatQueuedForMachine(ctx, fx.chatID, true)
				require.NoError(t, err)

				send := func() error {
					req := sendMessageRequest(t, fx.chatID, "carry on")
					if clientID != "" {
						req.Msg.ClientMessageId = &clientID
					}
					_, err := svc.SendMessage(ctx, req)
					return err
				}
				err = send()
				require.Error(t, err)
				assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "sending again can succeed")
				assert.Empty(t, transcriptBodies(t, ctx, repo, fx.chatID), "nothing is saved")
				assert.Empty(t, queuedBodies(t, ctx, repo, fx.rootThreadID), "nothing is queued")
				assert.Empty(t, startsOf(temporal), "no run is started")
				var queued bool
				require.NoError(t, repo.ORM().QueryRow(ctx, `SELECT queued_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, fx.chatID).Scan(&queued))
				assert.True(t, queued, "refused before the send touches the chat")

				ok.Store(true)
				require.NoError(t, send())
				said := slices.Concat(transcriptBodies(t, ctx, repo, fx.chatID), queuedBodies(t, ctx, repo, fx.rootThreadID))
				assert.Equal(t, 1, countOf(said, "carry on"), "the message is there once: %v", said)
				requireLaunchedBySchedule(t, startsOf(temporal))
			})
		}
	}
}

func TestSendAgentMessage_UnreadableLaunchEventStartsNoRun(t *testing.T) {
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, repo *db.TestDB) (ctx context.Context, chatID, threadID string, temporal *closingRunTemporalClient)
	}{
		{"the run closes before the wake", func(t *testing.T, repo *db.TestDB) (context.Context, string, string, *closingRunTemporalClient) {
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
			return ctx, fx.chatID, fx.rootThreadID, &closingRunTemporalClient{closeOnWake: true}
		}},
		{"a stopped sub-agent of an ended run", func(t *testing.T, repo *db.TestDB) (context.Context, string, string, *closingRunTemporalClient) {
			ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
			stopSubAgent(t, repo, ctx, fx, db.ThreadStatusFailed, db.Failed())
			stoppedSpawnRun(t, repo, ctx, fx, "tc-stopped")
			require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.rootThreadID, db.Completed()))
			chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
			require.NoError(t, err)
			workflowName := "builtin://agent"
			chat.WorkflowName = &workflowName
			require.NoError(t, rowreads.Of(repo).UpdateChat(ctx, chat))
			return ctx, fx.chatID, fx.childThreadID, &closingRunTemporalClient{closed: true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, chatID, threadID, temporal := tc.setup(t, repo)
			launchByTrigger(t, ctx, repo, chatID)
			seedSelection(t, ctx, repo, chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
			svc := lateMessageService(repo, temporal)
			reads, ok := flakyTriggerReads(repo)
			svc.deps.TriggerReads = reads
			send := func() *reliantv1.SendAgentMessageResponse {
				resp, err := svc.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
					ChatId: chatID, ThreadId: threadID, Message: "carry on",
				}))
				require.NoError(t, err)
				return resp.Msg
			}

			assert.False(t, send().Success)
			assert.Empty(t, temporal.runsStarted(), "no run is started")
			assert.Empty(t, queuedBodies(t, ctx, repo, threadID), "the refused message is withdrawn")

			ok.Store(true)
			// The second attempt meets the run as the first did.
			temporal.mu.Lock()
			temporal.closed = !temporal.closeOnWake
			temporal.mu.Unlock()
			again := send()
			require.True(t, again.Success, again.Message)
			assert.Equal(t, []string{"carry on"}, queuedBodies(t, ctx, repo, threadID))
			requireLaunchedBySchedule(t, startsOf(temporal))
		})
	}
}

func TestContinueQueued_UnreadableLaunchEventLeavesTheMessageQueued(t *testing.T) {
	t.Parallel()

	f := newContinueFixture(t, false)
	launchByTrigger(t, f.ctx, f.repo, f.chatID)
	f.queueForMachine(t)
	reads, ok := flakyTriggerReads(f.repo)
	f.svc.deps.TriggerReads = reads

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)
	require.Error(t, err)
	assert.False(t, started)
	assert.Empty(t, f.temporal.runsStarted(), "no run is started")
	assert.Equal(t, reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE, f.activity(t), "the next attempt delivers it")

	ok.Store(true)
	started, err = f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.True(t, started)
	var starts []v2.WorkflowInput
	for _, run := range f.temporal.runsStarted() {
		starts = append(starts, run.input)
	}
	requireLaunchedBySchedule(t, starts)
}

func TestCompactChat_UnreadableLaunchEventStartsNothing(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	launchByTrigger(t, ctx, repo, fx.chatID)
	(&compactionFixture{t: t, ctx: ctx, repo: repo, chatID: fx.chatID}).canCompact(fx.rootThreadID)
	temporal := &inputCapturingTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}}
	svc := scopeService(repo, temporal, nil)
	reads, ok := flakyTriggerReads(repo)
	svc.deps.TriggerReads = reads
	compact := func() error {
		_, err := svc.CompactChat(ctx, connect.NewRequest(&reliantv1.CompactChatRequest{ChatId: fx.chatID, ThreadId: fx.rootThreadID}))
		return err
	}

	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(compact()))
	assert.Empty(t, temporal.inputs, "nothing is started")
	var recorded int
	require.NoError(t, repo.ORM().QueryRow(ctx, `SELECT count(*) FROM workflows WHERE id = $1`, core.CompactionWorkflowID(fx.chatID)).Scan(&recorded))
	assert.Zero(t, recorded, "an open record would block the chat")

	ok.Store(true)
	require.NoError(t, compact())
	requireLaunchedBySchedule(t, temporal.inputs)
}
