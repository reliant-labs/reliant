// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// setupGeneralChatFixture is a chat without a project, as StartChat makes one:
// general and with no machine. The column is set directly, as
// markChatNoMachine does: the handler has its own test.
func setupGeneralChatFixture(t *testing.T) *noMachineFixture {
	t.Helper()
	f := setupNoMachineFixture(t, true)
	_, err := f.h.DB().Exec(`UPDATE chats SET general_chat = true WHERE id = $1`, f.chat.ID)
	require.NoError(t, err)
	return f
}

// A general chat is offered the tools its node names that generalChatTools
// allows, and nothing else: not a tool a preset or the node adds beside them,
// not load_tool's reach, and not request_machine, which every other
// no-machine run is handed.
func TestCallLLM_GeneralChatIsOfferedOnlyItsAllowedTools(t *testing.T) {
	t.Parallel()

	f := setupGeneralChatFixture(t)
	declared := append([]string{"tag:coding:default", tools.ToolRemember, tools.ToolStartRun, tools.ToolNotify, tools.ToolGenerateVideo}, generalChatTools...)
	offered := f.offeredTools(t, declared, []string{"*"})

	// ask_user brings the read and retract sides of asking with it.
	want := append([]string{tools.ToolListPendingQuestions, tools.ToolWithdrawQuestion}, generalChatTools...)
	assert.ElementsMatch(t, want, offered)
	require.NotNil(t, f.caps)
	assert.ElementsMatch(t, offered, f.caps.Offered, "execute_tools enforces exactly what the model was shown")
	assert.False(t, f.caps.CanLoad(tools.ToolGenerateVideo), "load_tool reaches nothing in a general chat")
	assert.NotContains(t, offered, tools.ToolLoadTool)
	assert.False(t, f.caps.CanLoad(tools.ToolRequestMachine))
	assert.Zero(t, f.mcp.calls.Load(), "a general chat never asks an MCP server for its tools")
}

// A general chat offered tools is told when to use them and what it still
// cannot reach.
func TestCallLLM_GeneralChatWithToolsIsToldWhatItCannotReach(t *testing.T) {
	t.Parallel()

	req, _ := generalChatTurn(t, tools.ToolWebSearch)
	require.Len(t, req.Tools, 1)
	assert.Contains(t, req.Prompts, generalChatToolsNote)
}

// generate_image's save_to and repo write into a project. A general chat has
// none, so they are bound and the model is never shown them.
func TestCallLLM_GeneralChatImageToolHidesItsProjectParameters(t *testing.T) {
	t.Parallel()

	req, caps := generalChatTurn(t, tools.ToolGenerateImage)
	require.Len(t, req.Tools, 1)
	offered := req.Tools[0]
	require.True(t, strings.HasPrefix(offered, tools.ToolGenerateImage+"\n"), offered)
	schema := offered[strings.LastIndex(offered, "\n")+1:]
	assert.Contains(t, schema, `"prompt"`, "control: the schema is the tool's")
	assert.NotContains(t, schema, `"save_to"`)
	assert.NotContains(t, schema, `"repo"`)
	assert.True(t, caps.Binds(tools.ToolGenerateImage), "execute_tools merges the bound values into the call")
}

// generalChatTurn runs one call_llm turn of a general chat whose node preloads
// the given tools, and returns what the model was sent and the turn's
// capability set.
func generalChatTurn(t *testing.T, preloaded ...string) (ambientRequest, *tools.Capabilities) {
	t.Helper()
	f := setupGeneralChatFixture(t)
	driver := &ambientCaptureDriver{}
	handler := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, f.h.Repo()), Mailbox: store.NewAgentMessageExtStore(f.h.Repo().ORM()), Threads: newThreadsFor(f.h), Spawns: store.NewToolCallExtStore(f.h.Repo().ORM()), ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: f.h.Repo().ORM()}), ConfigProvider: &staticConfigProvider{}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
		return driver, nil
	}})
	input := callLLMInput(f.chat.ID, f.chat.ID, "mock-model")
	input.Node.GetCallLlm().ToolsConfig = &reliantv1.ToolsConfig{PreloadedTools: celStringListLiteral(preloaded)}

	var out CallLLMOutput
	require.NoError(t, f.h.ExecuteActivity(handler.Execute, input, &out))
	require.Len(t, driver.sent, 1)
	return driver.sent[0], tools.CapabilitiesFromProto(out.GetCapabilities())
}

// A node that names no tools — builtin://conversation as runs loaded it
// before it declared any, with no execute_tools node to run a call — is
// offered none.
func TestCallLLM_GeneralChatNodeWithNoToolsIsOfferedNone(t *testing.T) {
	t.Parallel()

	f := setupGeneralChatFixture(t)
	assert.Empty(t, f.offeredTools(t, nil, nil))
	assert.Empty(t, f.offeredTools(t, []string{"tag:coding:default"}, []string{"*"}),
		"a node naming none of the allowed tools gets none, not request_machine")
}

// A general chat's tool call runs on the server, on a context marked as having
// no machine, like any no-machine run's.
func TestExecuteTools_GeneralChatRunsItsToolsWithNoMachine(t *testing.T) {
	t.Parallel()

	f := setupGeneralChatFixture(t)
	executor := &contextRecordingExecutor{}
	activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())})

	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(activity.Execute, ExecuteToolsInput{
		ChatID:    f.chat.ID,
		Thread:    f.chat.ID,
		ToolCalls: []message.ToolCall{{ID: "call-search", Name: tools.ToolWebSearch, Input: `{"query":"reliant"}`}},
	}, &output))

	require.Len(t, output.GetToolResults(), 1)
	assert.False(t, output.GetToolResults()[0].GetIsError())
	assert.True(t, executor.sawNoMachine.Load(), "the executor's context must carry the no-machine mark")
}

// Every tool a general chat may be offered runs without the user's machine.
func TestGeneralChatToolsRunWithoutAMachine(t *testing.T) {
	t.Parallel()

	for _, name := range generalChatTools {
		assert.False(t, tools.NeedsMachine(name), "%s needs a machine; a general chat has none", name)
	}
}
