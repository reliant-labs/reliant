// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// What a turn of an end user's run is sent: what the node wrote by name, and
// nothing a tag, "*" or a value from elsewhere reaches. Naming a tool no such
// run has fails the node.
func TestCallLLM_AnEndUsersRunIsSentWhatTheNodeWrote(t *testing.T) {
	t.Parallel()

	// offered is each sent tool's definition, of the last turn.
	offered := map[string]string{}
	// run sends one turn of an end user's chat, in its own database.
	run := func(names []string, written *activitytypes.WrittenConfig) ([]string, *tools.Capabilities, error) {
		t.Helper()
		h := NewIdempotencyTestHelper(t)
		defer h.Cleanup()
		ctx := context.Background()
		project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
		chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
		h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, "go")
		_, err := h.Repo().DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
		require.NoError(t, err)
		_, err = h.Repo().DB().Exec(`UPDATE chats SET end_user_id = 'eu-a' WHERE id = $1`, chat.ID)
		require.NoError(t, err)

		driver := &ambientCaptureDriver{}
		handler := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()), Threads: newThreadsFor(h), Spawns: store.NewToolCallExtStore(h.Repo().ORM()), Hub: nil, ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: h.Repo().ORM()}), ConfigProvider: ambientConfigProvider{&cfgpkg.Config{}}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return driver, nil
		}, MCPBinder: nil})
		input := callLLMInput(chat.ID, chat.ID, "mock-model")
		input.Runtime.EndUserRun, input.Runtime.Written = true, written
		input.Node.GetCallLlm().ToolsConfig = &reliantv1.ToolsConfig{
			PreloadedTools: &reliantv1.CelStringList{Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{Values: names}}},
			LoadableTools:  &reliantv1.CelStringList{Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{Values: []string{"*"}}}},
		}
		var out CallLLMOutput
		if err := h.ExecuteActivity(handler.Execute, input, &out); err != nil {
			return nil, nil, err
		}
		require.Len(t, driver.sent, 1)
		var sent []string
		for _, tool := range driver.sent[0].Tools {
			name := strings.SplitN(tool, "\n", 2)[0]
			sent = append(sent, name)
			offered[name] = tool
		}
		return sent, tools.CapabilitiesFromProto(out.GetCapabilities()), nil
	}

	names := []string{tools.ToolGetPlan, tools.ToolListRuns, "tag:coding:default"}
	sent, caps, err := run(names, &activitytypes.WrittenConfig{Tools: []string{tools.ToolGetPlan, tools.ToolListRuns}})
	require.NoError(t, err)
	require.Contains(t, sent, tools.ToolGetPlan)
	require.Contains(t, sent, tools.ToolListRuns)
	require.NotContains(t, sent, tools.ShellToolName, "a machine tool")
	require.NotContains(t, sent, tools.ToolReportBug, "a tag does not give it")
	require.False(t, caps.CanLoad(tools.ToolNotify), `"*" does not give it`)

	sent, caps, err = run([]string{tools.ToolGetPlan, tools.ToolListRuns}, nil)
	require.NoError(t, err)
	require.NotContains(t, sent, tools.ToolListRuns, "a name the node did not write")
	require.Contains(t, caps.Explain(tools.ToolListRuns), "exact name")

	_, _, err = run([]string{tools.ToolRemember}, &activitytypes.WrittenConfig{Tools: []string{tools.ToolRemember}})
	require.ErrorContains(t, err, "the node names the tool 'remember'")

	// A turn is not offered what only the workflow may set.
	_, caps, err = run([]string{"http__request"}, &activitytypes.WrittenConfig{
		Tools:  []string{"http__request"},
		Params: map[string][]string{"http__request": {"connection", "method", "url"}},
	})
	require.NoError(t, err)
	require.True(t, caps.Offers("http__request"))
	require.Contains(t, offered["http__request"], `"body"`)
	require.NotContains(t, offered["http__request"], `"headers"`)
	require.NotContains(t, offered["http__request"], `"query"`)

	// A value the run has a parameter with only one of reaches the decision.
	const sheet = "google_sheets__values_update"
	written := &activitytypes.WrittenConfig{
		Tools:  []string{sheet},
		Params: map[string][]string{sheet: {"spreadsheet_id", "value_input_option"}},
	}
	_, caps, err = run([]string{sheet}, written)
	require.NoError(t, err)
	require.NotContains(t, caps.EndUserNamed, sheet)
	written.OnlyValue = map[string][]string{sheet: {"value_input_option"}}
	_, caps, err = run([]string{sheet}, written)
	require.NoError(t, err)
	require.Contains(t, caps.EndUserNamed, sheet)

	// A name from elsewhere is left out, not an error.
	sent, _, err = run([]string{tools.ToolGetPlan, tools.ToolRemember}, nil)
	require.NoError(t, err)
	require.NotContains(t, sent, tools.ToolRemember)
}
