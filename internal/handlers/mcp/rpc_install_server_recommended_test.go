package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	mcp "github.com/reliant-labs/reliant/internal/handlers/mcp"
)

// recommendedInstall is a project with no MCP servers whose machine accepts
// every config write and server start. written is the mcp.json the machine
// was last told to write.
type recommendedInstall struct {
	svc *mcp.Service

	mu      sync.Mutex
	written string
	starts  int
	bundles int
}

func newRecommendedInstall(t *testing.T) *recommendedInstall {
	t.Helper()
	r := &recommendedInstall{}
	stored := `{"project":"{\"mcpServers\":{}}"}`
	store := ownedProjectRepo(t, stored)
	store.GetProjectConfigRecordFunc = func(_ context.Context, id string) (*core.ProjectConfigRecord, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		snapshot := stored
		return &core.ProjectConfigRecord{ProjectID: id, MCPConfigs: &snapshot}, nil
	}
	store.UpsertProjectConfigRecordFunc = func(_ context.Context, record *core.ProjectConfigRecord) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		stored = *record.MCPConfigs
		return nil
	}
	r.svc = newService(t, store, daemonFunc(func(command string, payload []byte) ([]byte, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		switch command {
		case "mcp.write_config":
			var req struct {
				Content string `json:"content"`
			}
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			r.written = req.Content
			return []byte(`{"success":true}`), nil
		case "mcp.manage_server":
			r.starts++
			return []byte(`{"success":true}`), nil
		case "mcp.install_skill_bundle":
			r.bundles++
			return []byte(`{"installed":1}`), nil
		default:
			return nil, errors.New("unexpected command: " + command)
		}
	}))
	return r
}

func (r *recommendedInstall) install(t *testing.T, name string, cfg *reliantv1.MCPServerConfig) *reliantv1.InstallServerResponse {
	t.Helper()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	resp, err := r.svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
		ProjectId: "p-1", Name: name, Scope: reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT, Config: cfg,
	}))
	require.NoError(t, err)
	return resp.Msg
}

// writtenServer is the server as the machine was told to write it to mcp.json.
func (r *recommendedInstall) writtenServer(t *testing.T, name string) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	var file struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.written), &file), "no mcp.json was written")
	server, ok := file.MCPServers[name]
	require.True(t, ok, "%s is not in the written mcp.json: %s", name, r.written)
	return server
}

// catalogConfig is the recommended entry's config as the settings UI sends
// it: the catalog's own, with the user's values merged into env.
func catalogConfig(t *testing.T, name string, env ...string) *reliantv1.MCPServerConfig {
	t.Helper()
	catalog, err := config.LoadRecommendedMCPs()
	require.NoError(t, err)
	for _, entry := range catalog.Recommended {
		if entry.Name != name {
			continue
		}
		cfg := &reliantv1.MCPServerConfig{
			Command: entry.Config.Command,
			Args:    entry.Config.Args,
			Type:    entry.Config.Type,
			Headers: entry.Config.Headers,
			Env:     env,
		}
		if entry.Config.URL != "" {
			url := entry.Config.URL
			cfg.Url = &url
		}
		return cfg
	}
	t.Fatalf("%s is not in the recommended catalog", name)
	return nil
}

// Serena indexes the tree it starts in. The proto config the UI sends has no
// dirScoped, so without the catalog's value every project would share one
// Serena process and read the first project's index.
func TestInstallServer_RecommendedSerenaIsWrittenDirScoped(t *testing.T) {
	t.Parallel()
	r := newRecommendedInstall(t)
	resp := r.install(t, "serena", catalogConfig(t, "serena"))
	require.True(t, resp.Success, resp.Message)
	assert.Equal(t, true, r.writtenServer(t, "serena")["dirScoped"])
}

// A server the user names serena but that runs something else is theirs:
// it gets nothing from the catalog entry.
func TestInstallServer_CustomServerNamedLikeAnEntryIsNotDirScoped(t *testing.T) {
	t.Parallel()
	r := newRecommendedInstall(t)
	resp := r.install(t, "serena", &reliantv1.MCPServerConfig{Command: "my-serena", Args: []string{"--stdio"}})
	require.True(t, resp.Success, resp.Message)
	assert.NotContains(t, r.writtenServer(t, "serena"), "dirScoped")
}

// What a recommended server requires comes from its entry's configFields and
// holds only for a config that runs that entry. Older installs of an entry,
// with the env names it used then, and custom servers that share a name,
// install as they did before.
func TestInstallServer_RequiredSettingsComeFromTheMatchingEntry(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		server     string
		cfg        func(t *testing.T) *reliantv1.MCPServerConfig
		wantRefuse string
	}{
		{
			name:       "recommended postgres without a DSN",
			server:     "postgres",
			cfg:        func(t *testing.T) *reliantv1.MCPServerConfig { return catalogConfig(t, "postgres", "DSN=") },
			wantRefuse: "missing required configuration value: DSN",
		},
		{
			name:   "recommended postgres with a DSN",
			server: "postgres",
			cfg: func(t *testing.T) *reliantv1.MCPServerConfig {
				return catalogConfig(t, "postgres", "DSN=postgresql://ro:pw@localhost:5432/app")
			},
		},
		{
			name:   "recommended postgres with a DSN that is not a postgres URL",
			server: "postgres",
			cfg: func(t *testing.T) *reliantv1.MCPServerConfig {
				return catalogConfig(t, "postgres", "DSN=mysql://ro@db/app")
			},
			wantRefuse: "DSN: Must start with postgres:// or postgresql://",
		},
		{
			name:   "a DSN given as a reference the machine resolves",
			server: "postgres",
			cfg: func(t *testing.T) *reliantv1.MCPServerConfig {
				return catalogConfig(t, "postgres", "DSN=${DATABASE_URL}")
			},
		},
		{
			name:   "postgres installed from the old entry, with its old env name",
			server: "postgres",
			cfg: func(*testing.T) *reliantv1.MCPServerConfig {
				return &reliantv1.MCPServerConfig{
					Command: "bash",
					Args:    []string{"-lc", `npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"`},
					Env:     []string{"POSTGRES_CONNECTION_STRING=postgresql://u:p@localhost/db"},
				}
			},
		},
		{
			name:   "sentry installed from the old entry, with its old env name",
			server: "sentry",
			cfg: func(*testing.T) *reliantv1.MCPServerConfig {
				return &reliantv1.MCPServerConfig{
					Command: "npx",
					Args:    []string{"-y", "@sentry/mcp-server"},
					Env:     []string{"SENTRY_ACCESS_TOKEN=sntryu_old"},
				}
			},
		},
		{
			name:       "recommended stripe without its key",
			server:     "stripe",
			cfg:        func(t *testing.T) *reliantv1.MCPServerConfig { return catalogConfig(t, "stripe") },
			wantRefuse: "missing required configuration value: STRIPE_AGENT_API_KEY",
		},
		{
			name:       "recommended linear without its key",
			server:     "linear",
			cfg:        func(t *testing.T) *reliantv1.MCPServerConfig { return catalogConfig(t, "linear") },
			wantRefuse: "missing required configuration value: LINEAR_API_KEY",
		},
		{
			name:   "a custom http server named linear",
			server: "linear",
			cfg: func(*testing.T) *reliantv1.MCPServerConfig {
				url := "https://linear.internal.example.com/mcp"
				return &reliantv1.MCPServerConfig{Type: "http", Url: &url}
			},
		},
		{
			name:   "supabase installed when it was recommended, with its settings",
			server: "supabase",
			cfg: func(*testing.T) *reliantv1.MCPServerConfig {
				url := "https://mcp.supabase.com/mcp?project_ref=${SUPABASE_PROJECT_REF}"
				return &reliantv1.MCPServerConfig{
					Type: "http", Url: &url,
					Env:     []string{"SUPABASE_PROJECT_REF=abc", "SUPABASE_ACCESS_TOKEN=sbp_old"},
					Headers: map[string]string{"Authorization": "Bearer ${SUPABASE_ACCESS_TOKEN}"},
				}
			},
		},
		{
			name:   "recommended context7 with a key in the wrong format",
			server: "context7",
			cfg: func(t *testing.T) *reliantv1.MCPServerConfig {
				return catalogConfig(t, "context7", "CONTEXT7_API_KEY=not-a-key")
			},
			wantRefuse: "CONTEXT7_API_KEY: API key must start with 'ctx7sk-'",
		},
		{
			name:   "aws needs no setting: its region is optional",
			server: "aws",
			cfg:    func(t *testing.T) *reliantv1.MCPServerConfig { return catalogConfig(t, "aws") },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRecommendedInstall(t)
			resp := r.install(t, tt.server, tt.cfg(t))
			if tt.wantRefuse != "" {
				assert.False(t, resp.Success)
				assert.Contains(t, resp.Message, tt.wantRefuse)
				assert.Empty(t, r.written, "a refused install writes nothing")
				return
			}
			require.True(t, resp.Success, resp.Message)
			r.writtenServer(t, tt.server)
		})
	}
}

// Every hosted entry installs as the catalog writes it: its URL and its one
// header keep their ${VAR} references, which the daemon fills from the env
// block on the user's machine, and the setting the user entered lands there.
func TestInstallServer_HostedEntriesKeepTheirURLAndHeader(t *testing.T) {
	t.Parallel()
	catalog, err := config.LoadRecommendedMCPs()
	require.NoError(t, err)
	hosted := 0
	for _, entry := range catalog.Recommended {
		if entry.Config.Type != string(config.MCPHTTP) {
			continue
		}
		hosted++
		t.Run(entry.Name, func(t *testing.T) {
			t.Parallel()
			var env []string
			want := map[string]any{}
			for _, field := range entry.ConfigFields {
				value := "dummy-" + field.Key
				if field.Key == "CONTEXT7_API_KEY" {
					value = "ctx7sk-dummy-0123456789abcdef"
				}
				env = append(env, field.Key+"="+value)
				want[field.Key] = value
			}
			r := newRecommendedInstall(t)
			resp := r.install(t, entry.Name, catalogConfig(t, entry.Name, env...))
			require.True(t, resp.Success, resp.Message)

			written := r.writtenServer(t, entry.Name)
			assert.Equal(t, "http", written["type"])
			assert.Equal(t, entry.Config.URL, written["url"])
			wantHeaders := map[string]any{}
			for k, v := range entry.Config.Headers {
				wantHeaders[k] = v
			}
			assert.Equal(t, wantHeaders, written["headers"])
			assert.Equal(t, want, written["env"])
		})
	}
	require.GreaterOrEqual(t, hosted, 4, "context7, github, linear and stripe are hosted entries")
}

// Settings edits a server through its recommended entry's guided fields only
// when the server names that entry (recommended_name), so the server sets it
// only for a config that runs the entry. An install of an older entry reads
// other env keys, and a custom server sharing a name reads its own; naming
// the entry for either would have Edit save values the server never reads.
func TestListServers_NamesTheRecommendedEntryOnlyForAConfigThatRunsIt(t *testing.T) {
	t.Parallel()
	catalog, err := config.LoadRecommendedMCPs()
	require.NoError(t, err)
	entryConfig := func(name string, env map[string]string) mcp.MCPServerConfig {
		for _, entry := range catalog.Recommended {
			if entry.Name == name {
				return mcp.MCPServerConfig{Command: entry.Config.Command, Args: entry.Config.Args, Type: entry.Config.Type,
					URL: entry.Config.URL, Headers: entry.Config.Headers, Env: env, Enabled: new(bool)}
			}
		}
		t.Fatalf("%s is not in the recommended catalog", name)
		return mcp.MCPServerConfig{}
	}
	disabled := new(bool)
	servers := map[string]mcp.MCPServerConfig{
		"postgres": {Command: "bash", Args: []string{"-lc", `npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"`},
			Env: map[string]string{"POSTGRES_CONNECTION_STRING": "postgresql://u:p@db/app"}, Enabled: disabled},
		"linear": {Command: "npx", Args: []string{"-y", "linear-mcp-server"}, Env: map[string]string{"LINEAR_API_KEY": "lin_api_old"}, Enabled: disabled},
		"github": {Type: "http", URL: "https://github.internal.example.com/mcp", Enabled: disabled},
		"sentry": {Command: "npx", Args: []string{"-y", "@sentry/mcp-server"}, Env: map[string]string{"SENTRY_ACCESS_TOKEN": "old"}, Enabled: disabled},
		"supabase": {Type: "http", URL: "https://mcp.supabase.com/mcp?project_ref=${SUPABASE_PROJECT_REF}",
			Env: map[string]string{"SUPABASE_PROJECT_REF": "abc", "SUPABASE_ACCESS_TOKEN": "sbp_old"}, Enabled: disabled},
		"context7": {Command: "npx", Args: []string{"-y", "@upstash/context7-mcp"}, Env: map[string]string{"CONTEXT7_API_KEY": "ctx7sk-old"}, Enabled: disabled},
		"stripe":   entryConfig("stripe", map[string]string{"STRIPE_AGENT_API_KEY": "rk_test"}),
		"serena":   entryConfig("serena", nil),
		"my-tool":  {Command: "my-tool", Enabled: disabled},
	}
	file, err := json.Marshal(mcp.MCPConfigFile{MCPServers: servers})
	require.NoError(t, err)
	stored, err := json.Marshal(map[string]string{"project": string(file)})
	require.NoError(t, err)
	svc := newService(t, ownedProjectRepo(t, string(stored)), daemonFunc(func(command string, _ []byte) ([]byte, error) {
		return nil, errors.New("unexpected command: " + command)
	}))

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	resp, err := svc.ListServers(ctx, connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: "p-1"}))
	require.NoError(t, err)
	got := map[string]string{}
	for _, server := range resp.Msg.GetServers() {
		got[server.GetName()] = server.GetRecommendedName()
	}
	assert.Equal(t, map[string]string{
		"postgres": "", // the old command, reading POSTGRES_CONNECTION_STRING
		"linear":   "", // the old npm package
		"github":   "", // a custom URL under a catalog name
		"sentry":   "", // no longer recommended
		"supabase": "", // no longer recommended
		"context7": "", // the old npm package, not the hosted endpoint
		"stripe":   "stripe",
		"serena":   "serena",
		"my-tool":  "",
	}, got)
}

// A hosted server at an entry's own URL that takes its credential from another
// variable is not named as that entry: guided Configure would save a key its
// Authorization header never reads, and report success.
func TestListServers_HostedServerReadingAnotherVariableIsNotTheEntry(t *testing.T) {
	t.Parallel()
	const entryURL = "https://api.githubcopilot.com/mcp/"
	for header, want := range map[string]string{
		"Bearer ${GITHUB_PERSONAL_ACCESS_TOKEN}": "github",
		"Bearer ${GH_TOKEN}":                     "",
	} {
		file, err := json.Marshal(mcp.MCPConfigFile{MCPServers: map[string]mcp.MCPServerConfig{
			"github": {Type: "http", URL: entryURL, Headers: map[string]string{"Authorization": header},
				Env: map[string]string{"GH_TOKEN": "ghp_old"}, Enabled: new(bool)},
		}})
		require.NoError(t, err)
		stored, err := json.Marshal(map[string]string{"project": string(file)})
		require.NoError(t, err)
		svc := newService(t, ownedProjectRepo(t, string(stored)), daemonFunc(func(command string, _ []byte) ([]byte, error) {
			return nil, errors.New("unexpected command: " + command)
		}))
		ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
		resp, err := svc.ListServers(ctx, connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: "p-1"}))
		require.NoError(t, err)
		require.Len(t, resp.Msg.GetServers(), 1)
		assert.Equal(t, want, resp.Msg.GetServers()[0].GetRecommendedName(), header)
	}
}

// A server named like an entry with a bundled skill, but running something
// else, is the user's own: installing it writes no skill into the project.
func TestInstallServer_CustomServerNamedLikeAnEntryGetsNoBundledSkill(t *testing.T) {
	t.Parallel()
	r := newRecommendedInstall(t)
	resp := r.install(t, "github", &reliantv1.MCPServerConfig{Command: "my-github-mcp", Env: []string{"GITHUB_PERSONAL_ACCESS_TOKEN=x"}})
	require.True(t, resp.Success, resp.Message)
	r.mu.Lock()
	bundles := r.bundles
	r.mu.Unlock()
	assert.Zero(t, bundles, "the github entry's skill bundle was installed for a custom server")

	resp = r.install(t, "github", catalogConfig(t, "github", "GITHUB_PERSONAL_ACCESS_TOKEN=x"))
	require.True(t, resp.Success, resp.Message)
	r.mu.Lock()
	defer r.mu.Unlock()
	assert.Equal(t, 1, r.bundles, "the github entry installs its skill bundle")
}
