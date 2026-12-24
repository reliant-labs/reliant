// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/daemonoffline"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// No test waits out a real refusal or a machine that is away.
func init() {
	groupFolderRefusalWait, groupFolderBatchWait, groupFolderRetryEvery = 40*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
}

// transientFolderErrors are the failures that say nothing about the folder.
func transientFolderErrors() map[string]error {
	return map[string]error{
		"finalizing a recovery": toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, toolexec.ErrRecoveryFinalizing.Error()),
		"timeout":               fmt.Errorf("daemon command: %w", toolexec.ErrDaemonTimeout),
		"interrupted":           fmt.Errorf("daemon command: %w", toolexec.ErrDaemonConnectionInterrupted),
		"reconnecting":          toolexec.ErrDaemonReconnecting,
		"asleep":                toolexec.ErrDaemonSuspended,
		"cancelled":             context.Canceled,
	}
}

func failingEnsure(err error) func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
	return func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) { return nil, err }
}

// groupTurns runs call_llm turns of one group chat, each on a new activity (a
// worker that remembers nothing), recording each turn's output in
// step_executions as the activity wrapper does.
type groupTurns struct {
	h                 *IdempotencyTestHelper
	chat              *db.Chat
	primaryDir        string
	api               *db.Project
	workflow, machine string
	router            *groupFolderRouter
}

func newGroupTurns(t *testing.T) *groupTurns {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	user := uuid.NewString()
	g := &groupTurns{h: h, primaryDir: t.TempDir(), workflow: uuid.NewString(), machine: testMachine}
	project := h.CreateTestProjectWithPath(ctx, uuid.NewString(), user, g.primaryDir)
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, user)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)
	h.CreateTestWorkflow(ctx, g.workflow, chat.ID)
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, h.Repo().ORM(), chat.ID, &g.machine))
	apiDir := t.TempDir()
	g.api = &db.Project{ID: uuid.NewString(), UserID: user, Name: "api", Path: apiDir}
	require.NoError(t, rowreads.Of(h.Repo()).CreateProject(ctx, g.api))
	installTestCheckout(t, h.Repo(), g.api.ID, user, apiDir)
	require.NoError(t, store.AttachChatProject(ctx, h.Repo().ORM(), &core.ChatProject{ChatID: chat.ID, ProjectID: g.api.ID, DaemonID: &g.machine, CreatedAt: time.Now()}))
	_, err := h.DB().ExecContext(ctx, `UPDATE chats SET project_group_id = $1 WHERE id = $2`, uuid.NewString(), chat.ID)
	require.NoError(t, err)
	g.chat = chat
	g.router = &groupFolderRouter{folder: "/home/u/.reliant/group-workspaces/" + chat.ID}
	return g
}

func (g *groupTurns) turn(t *testing.T) (*requestShapeDriver, *reliantv1.GroupFolderStatement) {
	t.Helper()
	repo := g.h.Repo()
	driver := &requestShapeDriver{}
	act := NewCallLLMActivity(CallLLMDeps{Mailbox: store.NewAgentMessageExtStore(repo.ORM()), ToolResults: toolCallsOf(repo), Store: catalogpintest.Repo(t, repo),
		Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Chats: &chataccess.MockService{}, Signaler: &threads.MockTemporalSignaler{}, ToolCanceler: &threads.MockToolCanceler{}}),
		Spawns: store.NewToolCallExtStore(repo.ORM()), ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}),
		ConfigProvider: &staticConfigProvider{}, GroupFolders: store.NewStepExecutionExtStore(repo.ORM()),
		DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return driver, nil
		},
	}).WithChatProjects(store.NewChatProjectExtStore(repo.ORM())).WithDaemonRouter(g.router)
	input := ActivityInput{
		Runtime: RuntimeContext{ChatID: g.chat.ID, Thread: g.chat.ID, WorkflowID: g.workflow},
		Node: &reliantv1.Node{Type: "call_llm", Args: &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{
			Model:       &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{Id: "mock-model"}}},
			ToolsConfig: &reliantv1.ToolsConfig{PreloadedTools: celStringListLiteral([]string{tools.ToolView, tools.ShellToolName, tools.ToolCreatePlan})},
		}}},
	}
	var output reliantv1.CallLLMOutput
	require.NoError(t, g.h.ExecuteActivity(act.Execute, input, &output))
	raw, err := json.Marshal(&output)
	require.NoError(t, err)
	recorded, ok := string(raw), true
	require.NoError(t, store.InsertStepExecution(context.Background(), repo.ORM(), &core.StepExecution{
		ID: uuid.NewString(), WorkflowID: g.workflow, StepID: "call_llm", ActivityName: "CallLLM", OutputJSON: &recorded, Success: &ok, CreatedAt: time.Now(),
	}))
	return driver, output.GetGroupFolder()
}

func assertSamePrompt(t *testing.T, want, got *requestShapeDriver) {
	t.Helper()
	assert.Equal(t, want.prompts, got.prompts, "the system prompt is byte-identical")
	assert.Equal(t, want.schemas, got.schemas, "and so is every tool's schema")
	assert.Equal(t, want.descriptions, got.descriptions, "and every tool's description")
}

// A machine that gives no answer about the folder for a moment leaves the
// turn's prompt and tools exactly as the last turn's, on a worker that never
// saw that turn, and for as many turns as it lasts.
func TestCallLLM_AMachineWithNoAnswerKeepsTheGroupChatsPrompt(t *testing.T) {
	t.Parallel()
	for name, failure := range transientFolderErrors() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGroupTurns(t)
			// One link is not ready, which the prompt says too.
			g.router.respond = func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
				resp := allReady(g.router.folder, req)
				resp.Links[1].Status = groupworkspace.LinkConflict
				return resp, nil
			}
			first, stated := g.turn(t)
			require.Contains(t, first.prompts[0], "Your working directory is: "+g.router.folder)
			require.Equal(t, g.machine, stated.GetDaemonId())

			g.router.respond = failingEnsure(failure)
			for range 2 {
				next, _ := g.turn(t)
				assertSamePrompt(t, first, next)
			}
		})
	}
}

// A daemon that finishes its recovery within the wait answers the same turn.
func TestCallLLM_ABriefRecoveryRefusalIsAskedAgain(t *testing.T) {
	t.Parallel()
	g := newGroupTurns(t)
	refusals := 1
	g.router.respond = func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
		if refusals > 0 {
			refusals--
			return nil, toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, toolexec.ErrRecoveryFinalizing.Error())
		}
		return allReady(g.router.folder, req), nil
	}
	turn, _ := g.turn(t)
	assert.Contains(t, turn.prompts[0], "Your working directory is: "+g.router.folder)
	assert.Len(t, g.router.sent(), 2)
}

// An answer changes the prompt, and is then the one a later turn without an
// answer states. A remembered answer is for the same links and machine only.
func TestCallLLM_AnAnswerOrAChangedAskChangesTheGroupChatsPrompt(t *testing.T) {
	t.Parallel()
	silent := failingEnsure(toolexec.ErrDaemonTimeout)
	for name, answer := range map[string]func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error){
		"older daemon": failingEnsure(errOlderDaemon),
		"no machine":   failingEnsure(toolexec.ErrNoDaemon),
		"primary not ready": func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
			resp := allReady("/home/u/folder", req)
			resp.Links[0].Status = groupworkspace.LinkMissing
			return resp, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGroupTurns(t)
			first, _ := g.turn(t)
			g.router.respond = answer
			changed, stated := g.turn(t)
			assert.Contains(t, changed.prompts[0], "Your working directory is: "+g.primaryDir)
			assert.NotEqual(t, first.prompts, changed.prompts)
			assert.NotEqual(t, first.schemas, changed.schemas)
			assert.Empty(t, stated.GetPath())
			g.router.respond = silent
			after, _ := g.turn(t)
			assertSamePrompt(t, changed, after)
		})
	}
	t.Run("links changed", func(t *testing.T) {
		t.Parallel()
		g := newGroupTurns(t)
		g.turn(t)
		_, err := g.h.DB().ExecContext(context.Background(), `UPDATE projects SET name = 'renamed' WHERE id = $1`, g.api.ID)
		require.NoError(t, err)
		g.router.respond = silent
		turn, stated := g.turn(t)
		assert.Contains(t, turn.prompts[0], "Your working directory is: "+g.primaryDir)
		assert.Nil(t, stated, "nothing was answered, so nothing is recorded")
	})
}

// A statement holds for its machine and its links alone.
func TestLastGroupFolderStatement_MatchesMachineAndLinks(t *testing.T) {
	t.Parallel()
	ask := &groupFolderAsk{names: []string{"a", "b"}, req: groupworkspace.EnsureRequest{Links: []groupworkspace.Link{{Name: "a", Target: "/a"}, {Name: "b", Target: "/b"}}}}
	raw, err := json.Marshal(ask.statement(&groupFolder{path: "/f", names: ask.names, ready: []bool{true, false}}, "m"))
	require.NoError(t, err)
	a := &CallLLMActivity{groupFolders: fixedStatements{"not json", `{"path":"/old","daemon_id":"other"}`, string(raw)}}
	last := a.lastGroupFolderStatement(context.Background(), "c", "w", "m", ask)
	require.NotNil(t, last)
	assert.Equal(t, &groupFolder{path: "/f", names: ask.names, ready: []bool{true, false}}, ask.folderOf(last))

	assert.Nil(t, a.lastGroupFolderStatement(context.Background(), "c", "w", "elsewhere", ask), "another machine")
	moved := &groupFolderAsk{names: ask.names, req: groupworkspace.EnsureRequest{Links: []groupworkspace.Link{{Name: "a", Target: "/a"}, {Name: "b", Target: "/moved"}}}}
	assert.Nil(t, a.lastGroupFolderStatement(context.Background(), "c", "w", "m", moved), "other links")
}

type fixedStatements []string

func (f fixedStatements) RecentGroupFolderStatements(context.Context, string, string) ([]string, error) {
	return f, nil
}

// folderBatch runs calls made for router's folder.
func folderBatch(t *testing.T, f *multiProjectChat, router *groupFolderRouter, executor *daemonLikeExecutor, calls ...message.ToolCall) *ExecuteToolsOutput {
	t.Helper()
	act := NewExecuteToolsActivity(catalogpintest.Repo(t, f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).WithDaemonRouter(router)
	input := (ExecuteToolsInput{ChatID: f.chat, Thread: f.chat, ProjectPath: f.primaryDir, ToolCalls: calls}).V3()
	for _, call := range input.Node.GetExecuteTools().ResolvedToolCalls {
		call.AdvertisedGroupFolder = router.folder
	}
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(act.Execute, input, &output))
	require.Len(t, output.ToolResults, len(calls))
	return &output
}

func shellCall() message.ToolCall {
	return message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: tools.ShellToolName, Input: `{"command":"ls"}`}
}

// Calls made for the folder wait for a machine that gives no answer, and run
// in the folder once it does.
func TestGroupFolder_ABatchWaitsForTheMachinesAnswer(t *testing.T) {
	t.Parallel()
	for name, failure := range transientFolderErrors() {
		if errors.Is(failure, toolexec.ErrDaemonPending) {
			continue // Not waited for: see the next test.
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, router := groupChat(t)
			failures := 2
			router.respond = func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
				if failures > 0 {
					failures--
					return nil, failure
				}
				return allReady(router.folder, req), nil
			}
			executor := &daemonLikeExecutor{}
			out := folderBatch(t, f, router, executor, shellCall())
			require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
			require.Len(t, executor.requests, 1)
			assert.Equal(t, router.folder, executor.requests[0].GroupFolder)
		})
	}
}

// While no answer comes, none of them runs, in the primary's checkout or
// anywhere, even when the workspace check gets no answer either.
// wait_for_machine is let through with a gate that asks again.
func TestGroupFolder_ABatchWithoutAnAnswerNeverRunsInThePrimarysCheckout(t *testing.T) {
	t.Parallel()
	for name, failure := range transientFolderErrors() {
		for _, workspaceToo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, workspace check too: %t", name, workspaceToo), func(t *testing.T) {
				t.Parallel()
				f, router := groupChat(t)
				router.respond = failingEnsure(failure)
				executor := &daemonLikeExecutor{}
				if workspaceToo {
					executor.ensure = func(toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) { return nil, failure }
				}
				wait := message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: tools.ToolWaitForMachine, Input: `{"timeout_seconds":60}`}
				out := folderBatch(t, f, router, executor, shellCall(), wait)
				refusal := out.ToolResults[0].GetContent()
				assert.True(t, out.ToolResults[0].GetIsError())
				assert.Contains(t, refusal, "no machine tools ran")
				assert.Contains(t, refusal, "wait_for_machine")
				assert.Equal(t, errors.Is(failure, toolexec.ErrDaemonPending), daemonoffline.IsToolResultContent(refusal), "a machine that is away reads as one")

				require.Len(t, executor.requests, 1, "only wait_for_machine ran")
				assert.Equal(t, tools.ToolWaitForMachine, executor.requests[0].ToolName)
				gate := executor.gates[0]
				require.NotNil(t, gate)
				assert.Contains(t, gate(context.Background()), "no machine tools ran", "still no answer")
				router.respond = nil
				assert.Empty(t, gate(context.Background()), "the machine answers: the wait ends")
			})
		}
	}
}
