package daemonruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// statusFor is the daemon's mcp.server_status reply for one project path,
// keyed by server name.
func statusFor(t *testing.T, projectPath string) map[string]mcpServerStatusEntry {
	t.Helper()
	payload, err := json.Marshal(mcpServerStatusRequest{ProjectPath: projectPath})
	require.NoError(t, err)
	out, err := handleMCPServerStatus(context.Background(), payload)
	require.NoError(t, err)
	var resp mcpServerStatusResponse
	require.NoError(t, json.Unmarshal(out, &resp))
	byName := make(map[string]mcpServerStatusEntry, len(resp.Servers))
	for _, entry := range resp.Servers {
		byName[entry.Name] = entry
	}
	return byName
}

// listToolsFor is the daemon's mcp.list_tools reply for one project's server.
func listToolsFor(t *testing.T, projectPath, server string) mcpListToolsResponse {
	t.Helper()
	payload, err := json.Marshal(mcpListToolsRequest{ProjectPath: projectPath, ServerName: server})
	require.NoError(t, err)
	out, err := handleMCPListTools(context.Background(), payload)
	require.NoError(t, err)
	var resp mcpListToolsResponse
	require.NoError(t, json.Unmarshal(out, &resp))
	return resp
}

// sharedServerFixture is one daemon whose project config the test sets per
// checkout, with an HTTP MCP server to start from it.
type sharedServerFixture struct {
	mgr     *mcp.Manager
	url     string
	configs map[string]map[string]projectconfig.MCPServer
}

func newSharedServerFixture(t *testing.T) *sharedServerFixture {
	t.Helper()
	projectconfig.UseUserConfigDirForTest(t, t.TempDir())
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	ts := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	t.Cleanup(ts.Close)

	f := &sharedServerFixture{mgr: mcp.NewManager(mcp.RoleDaemon), url: ts.URL + "/mcp", configs: map[string]map[string]projectconfig.MCPServer{}}
	t.Cleanup(func() { _ = f.mgr.Close() })
	f.mgr.SetProjectConfigResolver(func(_ context.Context, projectPath string) (*projectconfig.Config, error) {
		servers := map[string]projectconfig.MCPServer{
			// The built-in servers are left out of every project here.
			"reliant-docs":    {Enabled: false},
			"chrome-devtools": {Enabled: false},
		}
		for name, cfg := range f.configs[projectPath] {
			servers[name] = cfg
		}
		return &projectconfig.Config{MCPServers: servers}, nil
	})
	prev := mcpMgr()
	SetMCPManager(f.mgr)
	t.Cleanup(func() { SetMCPManager(prev) })
	return f
}

func (f *sharedServerFixture) linear() projectconfig.MCPServer {
	return projectconfig.MCPServer{Type: projectconfig.MCPHTTP, URL: f.url, Enabled: true,
		Headers: map[string]string{"Authorization": "Bearer ${LINEAR_API_KEY}"}}
}

// Settings asked a checkout of a project whether its MCP server was running,
// and was told no when the daemon had started it for another checkout (a
// worktree) of the same project: one client per server name, status only for
// the paths that loaded it.
func TestServerStatus_ReportsASharedServerAnotherCheckoutStarted(t *testing.T) {
	f := newSharedServerFixture(t)
	main, worktree := t.TempDir(), t.TempDir()
	f.configs[main] = map[string]projectconfig.MCPServer{"linear": f.linear()}
	f.configs[worktree] = map[string]projectconfig.MCPServer{"linear": f.linear()}

	f.mgr.EnsureProjectServersLoaded(context.Background(), worktree)
	require.Contains(t, statusFor(t, worktree), "linear")

	got, ok := statusFor(t, main)["linear"]
	require.True(t, ok, "a server running with this checkout's config is reported for it")
	require.True(t, got.Connected)
	require.True(t, got.Healthy)
	require.NotNil(t, got.ServerInfo)
	require.Empty(t, listToolsFor(t, main, "linear").Error, "what the status reports, the listing lists")

	// A restart from one checkout (an auth error, a config edit) untracks the
	// server for every checkout; the others still see it running.
	require.NoError(t, f.mgr.RemoveProjectServer(worktree, "linear", "auth"))
	f.mgr.EnsureProjectServersLoaded(context.Background(), worktree)
	require.Contains(t, statusFor(t, worktree), "linear")
	require.Contains(t, statusFor(t, main), "linear", "still running after another checkout restarted it")
}

// What a checkout would not run as it is is not reported for it, and no
// server outside its own config is named in its reply.
func TestServerStatus_LeavesOutSharedServersThisCheckoutWouldNotRun(t *testing.T) {
	cases := []struct {
		name string
		// other is what the checkout that did not load the server declares.
		other func(f *sharedServerFixture) map[string]projectconfig.MCPServer
		// running alters the server the worktree starts.
		running func(cfg projectconfig.MCPServer) projectconfig.MCPServer
	}{
		{
			name: "disabled in this checkout",
			other: func(f *sharedServerFixture) map[string]projectconfig.MCPServer {
				c := f.linear()
				c.Enabled = false
				return map[string]projectconfig.MCPServer{"linear": c}
			},
		},
		{
			name: "configured differently in this checkout",
			other: func(f *sharedServerFixture) map[string]projectconfig.MCPServer {
				c := f.linear()
				c.Headers = map[string]string{"Authorization": "Bearer ${OTHER_KEY}"}
				return map[string]projectconfig.MCPServer{"linear": c}
			},
		},
		{
			name:  "not configured in this checkout",
			other: func(*sharedServerFixture) map[string]projectconfig.MCPServer { return nil },
		},
		{
			// The shared client of a dir-scoped server works on the tree that
			// started it; this checkout gets its own.
			name:    "dir-scoped",
			running: func(c projectconfig.MCPServer) projectconfig.MCPServer { c.DirScoped = true; return c },
		},
		{
			// The worktree has the file the server needs; this checkout does not.
			name: "this checkout lacks the files it requires",
			running: func(c projectconfig.MCPServer) projectconfig.MCPServer {
				c.RequiresFiles = []string{"go.mod"}
				return c
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSharedServerFixture(t)
			other, worktree := t.TempDir(), t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(worktree, "go.mod"), []byte("module x\n"), 0o644))
			running := f.linear()
			if tc.running != nil {
				running = tc.running(running)
			}
			f.configs[worktree] = map[string]projectconfig.MCPServer{"linear": running}
			f.configs[other] = map[string]projectconfig.MCPServer{"linear": running}
			if tc.other != nil {
				f.configs[other] = tc.other(f)
			}

			f.mgr.EnsureProjectServersLoaded(context.Background(), worktree)
			require.Contains(t, statusFor(t, worktree), "linear", "running for the checkout that started it")

			require.NotContains(t, statusFor(t, other), "linear")
			require.NotEmpty(t, listToolsFor(t, other, "linear").Error)
		})
	}
}
