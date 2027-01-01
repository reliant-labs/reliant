// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/stretchr/testify/require"
)

func TestCalendarCompatibilityWritesResolveNotificationsBeforeApproval(t *testing.T) {
	m, err := catalog.MustBuiltin().Manifest("google_calendar", 1)
	require.NoError(t, err)
	inputs := map[string]string{
		"create_event":     `{"summary":"meeting","startTime":"2027-01-01T12:00:00Z","endTime":"2027-01-01T13:00:00Z"}`,
		"update_event":     `{"eventId":"event"}`,
		"delete_event":     `{"eventId":"event"}`,
		"respond_to_event": `{"eventId":"event","responseStatus":"accepted"}`,
	}
	for id, input := range inputs {
		t.Run(id, func(t *testing.T) {
			var calls int
			wantNotification := "NONE"
			reg := httpaction.NewExecutorRegistry()
			require.NoError(t, reg.Register("mcp", func(_ context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
				calls++
				require.Equal(t, wantNotification, call.Params["notificationLevel"])
				return &httpaction.Result{Content: "ok"}, nil
			}))
			t.Cleanup(UseIntegrationRunner(httpaction.NewRunner(netguard.New()).WithExecutors(reg)))
			for _, a := range m.GetActions() {
				if a.GetId() != id {
					continue
				}
				name := manifest.ToolName(m, a)
				require.NotEmpty(t, DeprecatedTool(name))
				require.Contains(t, ExpandToolFilter([]string{name}, nil), name)
				require.NotContains(t, ExpandToolFilter([]string{"google_calendar__*"}, nil), name)
				tool := newIntegrationTool(m, a, &toolCredSource{}, nil, nil)
				run := func(ctx context.Context, input string) ToolResponse {
					resp, err := tool.Run(&rctx.ToolContext{Context: noLaunch(ctx), ChatID: "run", Thread: "run"}, ToolCall{ID: "tc-1", Name: name, Input: input})
					require.NoError(t, err)
					require.False(t, resp.IsError, resp.Content)
					return resp
				}
				resp := run(context.Background(), input)
				ir, ok := decodeInputRequired(t, resp)
				require.True(t, ok, resp.Metadata)
				require.Contains(t, ir.BodyMarkdown, `"notificationLevel": "NONE"`)
				require.Zero(t, calls)
				run(reliantResume(ir.RequestState, toolinput.ActionAccept, confirmAllowOnce), input)
				require.Equal(t, 1, calls)
			}
		})
	}
}
