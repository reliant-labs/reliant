package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	mcp "github.com/reliant-labs/reliant/internal/handlers/mcp"
	mcpclient "github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
)

// Agents reuse a machine's list of MCP tools for some minutes. A restart can
// change what a server offers with its config unchanged, so it is recorded
// where they look: after the machine answered, or a list made while the old
// server was still running would count as the newer one. A record that cannot
// be written does not fail the restart.
func TestRestartServer_TellsAgentsToListTheToolsAgain(t *testing.T) {
	t.Parallel()
	const stored = `{"project":"{\"mcpServers\":{\"docs\":{\"type\":\"http\",\"url\":\"https://docs.example.com/mcp\",\"enabled\":true}}}"}`

	for name, writeErr := range map[string]error{"recorded": nil, "the record fails": errors.New("db down")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var events []string
			repo := ownedProjectRepo(t, stored)
			svc := mcp.NewTestMCP(t, mcp.WithMCPDeps(mcp.Deps{
				Logger: testkit.Logger(t), Config: config.Defaults(), Repo: repo, ProjectRows: &mcp.MockProjectReader{}, Projects: projectaccesstest.For(repo), ProjectConfigs: repo,
				Refetch: &mcp.MockUserRefetch{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }},
				Router: daemonFunc(func(_ string, payload []byte) ([]byte, error) {
					var req struct {
						Action string `json:"action"`
					}
					if err := json.Unmarshal(payload, &req); err != nil {
						return nil, err
					}
					events = append(events, req.Action)
					return []byte(`{"success":true}`), nil
				}),
				SetUserSetting: func(_ context.Context, userID, key, value string) error {
					require.Equal(t, "test-user", userID)
					require.Equal(t, mcpclient.ToolsChangedSettingKey, key)
					require.NotEmpty(t, value)
					events = append(events, "stamp")
					return writeErr
				},
			}))

			resp, err := svc.RestartServer(mcp.AuthedContext(t), connect.NewRequest(&pb.RestartServerRequest{ProjectId: "p-1", Name: "docs"}))
			require.NoError(t, err)
			require.True(t, resp.Msg.GetSuccess())
			require.Equal(t, []string{"remove", "stamp", "add", "stamp"}, events)
		})
	}
}
