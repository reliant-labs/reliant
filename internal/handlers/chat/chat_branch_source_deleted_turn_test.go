// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/models/message"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// The turns of a branch whose source chat is deleted, through the activities
// its runs use: the model is asked, with the branch's own messages and no
// memory.

const (
	savedMemory  = "SAVED_MEMORY_7c1e"
	modelsAnswer = "MODELS_ANSWER_7c1e"
)

type savedMemoryConfig struct{}

func (savedMemoryConfig) GetProjectConfig(context.Context, cfgpkg.ProjectRef) (*cfgpkg.Config, error) {
	return &cfgpkg.Config{GlobalMemoryMD: savedMemory}, nil
}

// askedModel records each request it is sent, prompts and messages.
type askedModel struct{ requests []string }

func (m *askedModel) Name() string                      { return "asked-model" }
func (m *askedModel) Model() models.Model               { return models.Model{ID: "mock-model", Name: "Mock Model"} }
func (m *askedModel) ValidateKey(context.Context) error { return nil }

func (m *askedModel) SendMessages(_ context.Context, prompts []string, msgs []message.Message, _ []tools.Tool) (*llm.DriverResponse, error) {
	sent, err := json.Marshal([]any{prompts, msgs})
	if err != nil {
		return nil, err
	}
	m.requests = append(m.requests, string(sent))
	return &llm.DriverResponse{Content: modelsAnswer, FinishReason: message.FinishReasonEndTurn, Usage: llm.TokenUsage{TokenCount: 10}}, nil
}

func (m *askedModel) StreamResponse(ctx context.Context, prompts []string, msgs []message.Message, offered []tools.Tool) <-chan llm.DriverEvent {
	ch := make(chan llm.DriverEvent, 1)
	resp, err := m.SendMessages(ctx, prompts, msgs, offered)
	if err != nil {
		ch <- llm.DriverEvent{Type: llm.EventError, Error: err}
	} else {
		ch <- llm.DriverEvent{Type: llm.EventComplete, Response: resp}
	}
	close(ch)
	return ch
}

// requests are the activities' over model.
func (e *sourceDeletedEnv) requests(t *testing.T, model *askedModel) *handlers.CallLLMActivity {
	t.Helper()
	o := e.repo.ORM()
	return handlers.NewCallLLMActivity(handlers.CallLLMDeps{
		Store: catalogpintest.Repo(t, e.repo), Mailbox: store.NewAgentMessageExtStore(o), Threads: e.svc.threads,
		Spawns: store.NewToolCallExtStore(o), ToolResults: handlers.NewToolCalls(o), Turns: store.NewThreadRequestSnapshotExtStore(o),
		ConfigProvider: savedMemoryConfig{},
		DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return model, nil
		},
	}).WithUsageRecorder(llmusagetest.New(t, e.repo))
}

// turn asks the model for the next turn of thread in chatID, and returns the
// one request it was sent.
func (e *sourceDeletedEnv) turn(t *testing.T, chatID, thread string) (string, error) {
	t.Helper()
	model := &askedModel{}
	none := func() *reliantv1.CelStringList {
		return &reliantv1.CelStringList{Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{}}}
	}
	suite := &temporaltest.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	call := e.requests(t, model)
	env.RegisterActivity(call.Execute)
	_, err := env.ExecuteActivity(call.Execute, handlers.ActivityInput{
		Runtime: handlers.RuntimeContext{ChatID: chatID, Thread: thread},
		Node: &reliantv1.Node{Type: "call_llm", Args: &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{
			Model:       &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{Id: "mock-model"}}},
			ToolsConfig: &reliantv1.ToolsConfig{PreloadedTools: none(), LoadableTools: none()},
		}}},
	})
	if err != nil {
		require.Empty(t, model.requests, "a turn that fails asks no model")
		return "", err
	}
	require.Len(t, model.requests, 1)
	return model.requests[0], nil
}

// compact compacts the branch, as its owner asks for it.
func (e *sourceDeletedEnv) compact(t *testing.T) {
	t.Helper()
	model := &askedModel{}
	suite := &temporaltest.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	compact := handlers.NewCompactActivity(handlers.CompactDeps{Store: catalogpintest.Repo(t, e.repo), Threads: e.svc.threads,
		Workflows: store.NewWorkflowExtStore(e.repo.ORM()), Requests: e.requests(t, model)})
	env.RegisterActivity(compact.Execute)
	val, err := env.ExecuteActivity(compact.Execute, handlers.ActivityInput{
		Runtime: handlers.RuntimeContext{ChatID: e.branchID, Thread: e.branchID},
		Node: &reliantv1.Node{Type: "compact", Args: &reliantv1.Node_Compact{Compact: &reliantv1.CompactArgs{
			Force: &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}},
		}}},
	})
	require.NoError(t, err)
	var out handlers.CompactOutput
	require.NoError(t, val.Get(&out))
	require.Empty(t, out.GetSkippedReason())
	require.Contains(t, out.GetMessage().GetText(), modelsAnswer)
	require.Len(t, model.requests, 1)
}

// requireAnswered takes chatID's next turn and requires its request to hold own
// and neither memory nor what the source chat said.
func (e *sourceDeletedEnv) requireAnswered(t *testing.T, chatID string, own ...string) {
	t.Helper()
	sent, err := e.turn(t, chatID, chatID)
	require.NoError(t, err)
	for _, text := range own {
		assert.Contains(t, sent, text)
	}
	assert.NotContains(t, sent, savedMemory)
	assert.NotContains(t, sent, "source answer")
	thread, err := store.GetThread(e.ctx, e.repo.ORM(), chatID)
	require.NoError(t, err)
	assert.True(t, thread.ExcludeAmbientMemory, "recorded, so that later turns keep it")
}

func (e *sourceDeletedEnv) send(t *testing.T, chatID, text string) {
	t.Helper()
	_, err := e.svc.SendMessage(e.ctx, sendMessageRequest(t, chatID, text))
	require.NoError(t, err)
}

func TestABranchTakesTurnsAfterItsSourceChatIsDeleted(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	sent, err := e.turn(t, e.branchID, e.branchID)
	require.NoError(t, err)
	for _, text := range []string{"source answer", "branch question", savedMemory} {
		require.Contains(t, sent, text, "while its source is there")
	}
	e.answer(t, e.branchID, "branch answer")

	e.deleteSource(t)
	e.send(t, e.branchID, "and now?")
	e.requireAnswered(t, e.branchID, "branch question", "branch answer", "and now?")
	e.answer(t, e.branchID, "second answer")
	e.send(t, e.branchID, "and then?")
	e.requireAnswered(t, e.branchID, "second answer", "and then?")
}

func TestABranchNeverStartedTakesTurnsAfterItsSourceChatIsDeleted(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.deleteSource(t)
	e.startBranch(t, "branch question")
	e.requireAnswered(t, e.branchID, "branch question")
}

func TestABranchCompactedTakesTurnsAfterItsSourceChatIsDeleted(t *testing.T) {
	for _, when := range []string{"before the deletion", "after the deletion"} {
		t.Run(when, func(t *testing.T) {
			e := newSourceDeletedEnv(t)
			e.startBranch(t, "branch question")
			_, err := e.turn(t, e.branchID, e.branchID) // what a compaction repeats
			require.NoError(t, err)
			e.answer(t, e.branchID, "branch answer")
			if when == "before the deletion" {
				e.compact(t)
				e.deleteSource(t)
			} else {
				e.deleteSource(t)
				e.compact(t)
			}
			e.send(t, e.branchID, "and now?")
			e.requireAnswered(t, e.branchID, modelsAnswer, "and now?")
		})
	}
}

func TestABranchOfABranchTakesTurnsAfterTheFirstChatIsDeleted(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	e.answer(t, e.branchID, "branch answer")
	msgs := e.transcript(t, e.branchID)
	resp, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: e.branchID, MessageId: msgs[len(msgs)-1].ID}))
	require.NoError(t, err)
	second := resp.Msg.GetChat().GetId()
	_, err = e.start(t, func(r *reliantv1.StartChatRequest) {
		r.ChatId, r.ProjectId, r.Messages[0].Content = &second, "", "second question"
	})
	require.NoError(t, err)

	e.deleteSource(t)
	e.requireAnswered(t, second, "branch question", "branch answer", "second question")
}

func TestAMovedBranchTakesTurnsAfterItsSourceChatsProjectIsPurged(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	e.answer(t, e.branchID, "branch answer")
	e.moveBranchAndPurgeProject(t)

	e.send(t, e.branchID, "and now?")
	e.requireAnswered(t, e.branchID, "branch question", "branch answer", "and now?")
}

// A thread started from the branch follows it; one whose parent is missing
// inside its own chat takes no turn.
func TestAThreadOfABranchWhoseSourceChatIsDeleted(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	e.answer(t, e.branchID, "branch answer")
	e.deleteSource(t)

	started := func(mutate func(*threads.CreateWorkflowWithThreadOpts)) *db.Thread {
		t.Helper()
		id := uuid.NewString()
		opts := threads.CreateWorkflowWithThreadOpts{ChatID: e.branchID, ThreadID: id, Workflow: &db.Workflow{
			ID: id, ChatID: e.branchID, WorkflowName: "builtin://agent", Thread: id, Status: db.Active(), CreatedAt: time.Now().UTC()}}
		mutate(&opts)
		_, thread, _, err := e.svc.threads.CreateWorkflowWithThread(e.ctx, opts)
		require.NoError(t, err)
		return thread
	}
	agent := started(func(o *threads.CreateWorkflowWithThreadOpts) {
		o.ParentThread, o.Origin = &e.branchID, db.ThreadOriginSpawn
	})
	assert.True(t, agent.ExcludeAmbientMemory)
	fork := started(func(o *threads.CreateWorkflowWithThreadOpts) { o.ForkFromThread = &e.branchID })
	assert.True(t, fork.ExcludeAmbientMemory)

	for _, thread := range []*db.Thread{agent, fork} {
		_, err := e.repo.ORM().Bun().NewRaw(`UPDATE threads SET parent_thread_id = 'missing' WHERE id = ?`, thread.ID).Exec(e.ctx)
		require.NoError(t, err)
		_, err = e.turn(t, e.branchID, thread.ID)
		require.ErrorContains(t, err, "incomplete lineage", thread.Origin)
	}
}

// Memory learns from a branch by the same rule as its turns use it.
func TestMemoryLearnsFromABranchWhileItsSourceChatIsThere(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	learned := func() []string {
		t.Helper()
		rows, err := store.ListLearnableMemoryThreads(e.ctx, e.repo.ORM(), memscope.Seal(memscope.Grant{Actor: "test-user", Personal: true, AllNamespaces: true, OwnedOnly: true}),
			store.MemoryLearnableFilter{Since: time.Now().Add(-time.Hour), Cut: time.Now().Add(time.Hour)})
		require.NoError(t, err)
		ids := []string{}
		for _, r := range rows {
			ids = append(ids, r.ThreadID)
		}
		return ids
	}
	require.ElementsMatch(t, []string{e.sourceID, e.branchID}, learned())
	e.deleteSource(t)
	assert.Empty(t, learned())
}

func TestABranchFollowsItsSourceChatExcludedLater(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	_, err := store.ResolveThreadAmbientMemoryExclusion(e.ctx, e.repo.ORM(), e.sourceID, e.sourceID, true)
	require.NoError(t, err)
	sent, err := e.turn(t, e.branchID, e.branchID)
	require.NoError(t, err)
	assert.Contains(t, sent, "source answer")
	assert.NotContains(t, sent, savedMemory)
}
