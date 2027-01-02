// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

func literalTools(names ...string) *reliantv1.CelStringList {
	return &reliantv1.CelStringList{Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{Values: names}}}
}

// A turn's model is told of Tasks, by the guide's row and the tasks skill, when
// its owner has the tools, and not at all when they do not. The project's
// machine synced no such skill: the server brings it.
func TestCallLLM_TasksGuidanceGoesWithTheTools(t *testing.T) {
	t.Parallel()
	for name, entitled := range map[string]bool{"entitled": true, "not entitled": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := NewIdempotencyTestHelper(t)
			defer h.Cleanup()
			ctx := context.Background()
			project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
			chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
			h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, "what's on our board?")
			cfg := &cfgpkg.Config{}
			driver := &ambientCaptureDriver{}
			handler := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(h.Repo()), Messages: store.NewMessageExtStore(h.Repo().ORM()), Senders: store.NewThreadExtStore(h.Repo().ORM())}), Spawns: store.NewToolCallExtStore(h.Repo().ORM()), ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: h.Repo().ORM()}), ConfigProvider: ambientConfigProvider{cfg}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
				return driver, nil
			}}).WithFeatureGate(&featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, _ string) (bool, error) {
				return entitled && f == featuregate.Work, nil
			}})
			input := callLLMInput(chat.ID, chat.ID, "mock-model")
			args := input.Node.GetCallLlm()
			args.ToolsConfig = &reliantv1.ToolsConfig{PreloadedTools: literalTools(tools.ToolSkill), LoadableTools: literalTools("*")}
			var out CallLLMOutput
			require.NoError(t, h.ExecuteActivity(handler.Execute, input, &out))

			require.Len(t, driver.sent, 1)
			text := driver.sent[0].text(t)
			for _, marker := range []string{tasksRowStart, "- tasks: The organization's shared tasks and goals"} {
				if entitled {
					assert.Contains(t, text, marker)
				} else {
					assert.NotContains(t, text, marker)
				}
			}
			assert.Empty(t, cfg.Skills, "the shared config snapshot is left alone")
		})
	}
}

// The skill tool finds the tasks skill when the call runs, from the set the
// turn was offered with.
func TestExecuteTools_TheSkillToolLoadsTheTasksSkill(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	repo := h.Repo()
	project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)
	activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(repo), Rows: workspaceRowsOf(repo), ToolCalls: toolCallsOf(repo), ToolExecutor: serverToolExecutor(repo), Preemption: store.NewAgentMessageExtStore(repo.ORM())}).WithConfigProvider(ambientConfigProvider{&cfgpkg.Config{}})

	for name, entitled := range map[string]bool{"entitled": true, "not entitled": false} {
		caps := tools.ResolveCapabilities(tools.CapabilityInputs{
			Access:           tools.ResolveToolAccess([]string{tools.ToolSkill}, []string{tools.LoadableWildcard}, nil),
			Permission:       tools.PermissionMutating,
			EntitledFeatures: map[string]bool{string(featuregate.Work): entitled},
		})
		callID := "call-" + uuid.NewString()
		var output ExecuteToolsOutput
		require.NoError(t, h.ExecuteActivity(activity.Execute, ExecuteToolsInput{
			ChatID: chat.ID, Thread: chat.ID, Capabilities: caps.Proto(),
			ToolCalls: []message.ToolCall{{ID: callID, Name: tools.ToolSkill, Input: `{"action":"load","path":"tasks"}`}},
		}, &output))
		result := resultsByID(output.GetToolResults())[callID]
		require.NotNil(t, result, name)
		if entitled {
			assert.False(t, result.GetIsError(), result.GetContent())
			assert.Contains(t, result.GetContent(), "# Tasks and goals")
		} else {
			assert.NotContains(t, result.GetContent(), "# Tasks and goals")
		}
	}
}
