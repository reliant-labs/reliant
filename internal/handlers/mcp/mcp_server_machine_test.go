// Copyright (c) 2026 Reliant Labs
package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	mcp "github.com/reliant-labs/reliant/internal/handlers/mcp"
)

// storedMCPConfigs is the mcp_configs column holding servers per scope file
// ("user", "project", "local"), each disabled so no status is asked for.
func storedMCPConfigs(t *testing.T, scopes map[string][]string) string {
	t.Helper()
	stored := map[string]string{}
	for scope, names := range scopes {
		servers := map[string]mcp.MCPServerConfig{}
		for _, name := range names {
			servers[name] = mcp.MCPServerConfig{Command: name, Enabled: new(bool)}
		}
		file, err := json.Marshal(mcp.MCPConfigFile{MCPServers: servers})
		require.NoError(t, err)
		stored[scope] = string(file)
	}
	out, err := json.Marshal(stored)
	require.NoError(t, err)
	return string(out)
}

// The listed configuration is the last pusher's, and a global-scope server is
// one machine's ~/.reliant/mcp.json. So a server names a machine only when the
// checkout's machine declares it itself, in the scope it is listed from: the
// page says "All projects on <machine>", and a wrong name is worse than none.
func TestListServers_NamesTheMachineOnlyWhenItDeclaresTheServer(t *testing.T) {
	t.Parallel()
	listed := storedMCPConfigs(t, map[string][]string{
		"user":    {"everywhere", "elsewhere", "moved"},
		"project": {"team", "shadowed"},
	})
	own := storedMCPConfigs(t, map[string][]string{
		// "elsewhere" is another machine's global server; "moved" is this
		// machine's, but in the project file rather than its global one;
		// "shadowed" is in both of its files, so it is listed from project.
		"user":    {"everywhere", "shadowed"},
		"project": {"team", "moved", "shadowed"},
	})

	tests := []struct {
		name string
		own  func() (*string, error)
		want map[string]string
	}{
		{"the machine's own config", func() (*string, error) { return &own, nil },
			map[string]string{"everywhere": checkoutDaemon, "elsewhere": "", "moved": "", "team": checkoutDaemon, "shadowed": checkoutDaemon}},
		{"a machine that has synced nothing", func() (*string, error) { return nil, nil },
			map[string]string{"everywhere": "", "elsewhere": "", "moved": "", "team": "", "shadowed": ""}},
		{"a failed read", func() (*string, error) { return nil, errors.New("database is down") },
			map[string]string{"everywhere": "", "elsewhere": "", "moved": "", "team": "", "shadowed": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := ownedProjectRepo(t, listed)
			store.GetProjectMachineMCPConfigsJSONFunc = func(_ context.Context, projectID, daemonID string) (*string, error) {
				assert.Equal(t, "p-1", projectID)
				assert.Equal(t, checkoutDaemon, daemonID)
				return tt.own()
			}
			svc := newService(t, store, daemonFunc(func(command string, _ []byte) ([]byte, error) {
				return nil, errors.New("unexpected command: " + command)
			}))
			ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

			resp, err := svc.ListServers(ctx, connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: "p-1"}))
			require.NoError(t, err)
			got := map[string]string{}
			for _, server := range resp.Msg.GetServers() {
				got[server.GetName()] = server.GetDaemonId()
			}
			assert.Equal(t, tt.want, got)

			one, err := svc.GetServer(ctx, connect.NewRequest(&reliantv1.GetServerRequest{ProjectId: "p-1", Name: "everywhere"}))
			require.NoError(t, err)
			assert.Equal(t, tt.want["everywhere"], one.Msg.GetServer().GetDaemonId())
		})
	}
}
