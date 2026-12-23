package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	mcp "github.com/reliant-labs/reliant/internal/handlers/mcp"
)

// What older catalogs installed (release v1.82.0, recommended-mcps.yaml).
func oldPostgres(env map[string]string) mcp.MCPServerConfig {
	return mcp.MCPServerConfig{Command: "bash", Args: []string{"-lc", `npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"`}, Type: "stdio", Env: env}
}

func oldLinear(env map[string]string) mcp.MCPServerConfig {
	return mcp.MCPServerConfig{Command: "npx", Args: []string{"-y", "linear-mcp-server"}, Type: "stdio", Env: env}
}

func oldGithub(env map[string]string) mcp.MCPServerConfig {
	return mcp.MCPServerConfig{Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"}, Type: "stdio", Env: env}
}

func oldZen(env map[string]string) mcp.MCPServerConfig {
	return mcp.MCPServerConfig{Command: "uvx", Args: []string{"--from", "git+https://github.com/BeehiveInnovations/zen-mcp-server.git", "pal-mcp-server"}, Type: "stdio", Env: env}
}

func oldSerena() mcp.MCPServerConfig {
	return mcp.MCPServerConfig{Command: "uvx", Args: []string{"--from", "git+https://github.com/oraios/serena", "serena", "start-mcp-server"}, Type: "stdio"}
}

const linearKey = "lin_api_0123456789abcdefWXYZ" // #nosec G101 -- test fixture, not a credential

// attentionProject is project p-1 with MCP servers stored per scope ("user"
// is Global, "project", "local"), on a machine that records every config it
// is told to write and starts servers unless startErr says otherwise.
type attentionProject struct {
	svc *mcp.Service

	mu       sync.Mutex
	stored   map[string]string
	writes   []configWrite
	startErr func(cfg map[string]any) string
}

type configWrite struct {
	Scope   string `json:"scope"`
	Content string `json:"content"`
}

func newAttentionProject(t *testing.T, scopes map[string]map[string]mcp.MCPServerConfig) *attentionProject {
	t.Helper()
	p := &attentionProject{stored: map[string]string{}}
	for scope, servers := range scopes {
		file, err := json.Marshal(mcp.MCPConfigFile{MCPServers: servers})
		require.NoError(t, err)
		p.stored[scope] = string(file)
	}
	snapshot := func() *string {
		p.mu.Lock()
		defer p.mu.Unlock()
		raw, _ := json.Marshal(p.stored)
		s := string(raw)
		return &s
	}
	store := ownedProjectRepo(t, "")
	store.GetProjectMCPConfigsJSONFunc = func(context.Context, string) (*string, error) { return snapshot(), nil }
	store.GetProjectConfigRecordFunc = func(_ context.Context, id string) (*core.ProjectConfigRecord, error) {
		return &core.ProjectConfigRecord{ProjectID: id, MCPConfigs: snapshot()}, nil
	}
	store.UpsertProjectConfigRecordFunc = func(ctx context.Context, record *core.ProjectConfigRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return json.Unmarshal([]byte(*record.MCPConfigs), &p.stored)
	}
	p.svc = newService(t, store, daemonFunc(func(command string, payload []byte) ([]byte, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch command {
		case "mcp.server_status":
			return []byte(`{}`), nil
		case "mcp.write_config":
			var w configWrite
			if err := json.Unmarshal(payload, &w); err != nil {
				return nil, err
			}
			p.writes = append(p.writes, w)
			return []byte(`{"success":true}`), nil
		case "mcp.manage_server":
			var req struct {
				Action string         `json:"action"`
				Config map[string]any `json:"config"`
			}
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			if req.Action == "add" && p.startErr != nil {
				if msg := p.startErr(req.Config); msg != "" {
					return json.Marshal(map[string]any{"success": false, "error": msg})
				}
			}
			return []byte(`{"success":true}`), nil
		case "mcp.install_skill_bundle":
			return []byte(`{"installed":1}`), nil
		case "mcp.ensure_gitignore":
			return []byte(`{}`), nil
		default:
			return nil, errors.New("unexpected command: " + command)
		}
	}))
	return p
}

func userCtx() context.Context {
	return context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
}

func (p *attentionProject) list(t *testing.T) (map[string]*reliantv1.MCPServer, string) {
	t.Helper()
	resp, err := p.svc.ListServers(userCtx(), connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: "p-1"}))
	require.NoError(t, err)
	byName := map[string]*reliantv1.MCPServer{}
	for _, server := range resp.Msg.GetServers() {
		byName[server.GetName()] = server
	}
	wire, err := protojson.Marshal(resp.Msg)
	require.NoError(t, err)
	return byName, string(wire)
}

// lastWritten is the named server as the machine was last told to write it,
// with the scope it was written to.
func (p *attentionProject) lastWritten(t *testing.T, name string) (mcp.MCPServerConfig, string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NotEmpty(t, p.writes, "nothing was written")
	last := p.writes[len(p.writes)-1]
	var file mcp.MCPConfigFile
	require.NoError(t, json.Unmarshal([]byte(last.Content), &file))
	server, ok := file.MCPServers[name]
	require.True(t, ok, "%s is not in the written config: %s", name, last.Content)
	return server, last.Scope
}

// replaceConfig is what Settings' Replace sends: the replacement entry's own
// config, each setting the entry requires carried as the server's listed
// (masked) value.
func replaceConfig(t *testing.T, server *reliantv1.MCPServer) *reliantv1.MCPServerConfig {
	t.Helper()
	cfg := catalogConfig(t, server.GetAttention().GetReplacement())
	listed := map[string]string{}
	for _, kv := range server.GetConfig().GetEnv() {
		k, v, _ := strings.Cut(kv, "=")
		listed[k] = v
	}
	catalog, err := config.LoadRecommendedMCPs()
	require.NoError(t, err)
	for _, entry := range catalog.Recommended {
		if entry.Name != server.GetAttention().GetReplacement() {
			continue
		}
		for _, field := range entry.ConfigFields {
			if v, ok := listed[field.Key]; ok {
				cfg.Env = append(cfg.Env, field.Key+"="+v)
			}
		}
	}
	return cfg
}

func (p *attentionProject) install(t *testing.T, name string, scope reliantv1.ConfigScope, cfg *reliantv1.MCPServerConfig) *reliantv1.InstallServerResponse {
	t.Helper()
	resp, err := p.svc.InstallServer(userCtx(), connect.NewRequest(&reliantv1.InstallServerRequest{
		ProjectId: "p-1", Name: name, Scope: scope, Config: cfg,
	}))
	require.NoError(t, err)
	return resp.Msg
}

// ListServers flags what an older catalog installed, by what it runs: a
// renamed install is flagged, a custom server sharing a name is not, a
// disabled one is not, and what the catalog installs today never is.
func TestListServers_FlagsInstallsThatNeedAttention(t *testing.T) {
	t.Parallel()
	disabled := false
	disabledZen := oldZen(nil)
	disabledZen.Enabled = &disabled
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{
		"project": {
			"postgres":  oldPostgres(map[string]string{"POSTGRES_CONNECTION_STRING": "postgresql://u:secret@db/app"}),
			"linear":    oldLinear(map[string]string{"LINEAR_API_KEY": linearKey}),
			"my-linear": oldLinear(map[string]string{"LINEAR_API_KEY": linearKey}),
			"github":    oldGithub(map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": ""}),
			"zen":       {Command: "my-zen", Args: []string{"serve"}, Type: "stdio"},
			"old-zen":   disabledZen,
			"serena":    oldSerena(),
			"stripe": {Type: "http", URL: "https://mcp.stripe.com", Env: map[string]string{"STRIPE_AGENT_API_KEY": "rk_test_x"},
				Headers: map[string]string{"Authorization": "Bearer ${STRIPE_AGENT_API_KEY}"}},
		},
	})
	servers, wire := p.list(t)
	assert.NotContains(t, wire, linearKey, "a stored key reached the response")
	assert.NotContains(t, wire, "secret@db", "a stored connection string reached the response")

	type want struct {
		reason, fixNote, replacement string
		fix                          reliantv1.MCPAttentionFix
		needsSetup                   bool
		rank                         int32
	}
	got := map[string]*want{}
	for name, server := range servers {
		a := server.GetAttention()
		if a == nil {
			got[name] = nil
			continue
		}
		got[name] = &want{a.GetReason(), a.GetFixNote(), a.GetReplacement(), a.GetFix(), a.GetNeedsSetup(), a.GetRank()}
	}
	replace := reliantv1.MCPAttentionFix_MCP_ATTENTION_FIX_REPLACE
	assert.Equal(t, map[string]*want{
		"postgres": {"Its read-only mode can be bypassed", "opens setup for a stricter server. You enter your connection string there.", "postgres", replace, true, 0},
		"linear":   {"Searches hang", "switches to Linear's own server. Your saved key is kept.", "linear", replace, false, 1},
		// Renamed: flagged all the same, replaced under its own name.
		"my-linear": {"Searches hang", "switches to Linear's own server. Your saved key is kept.", "linear", replace, false, 1},
		// No token stored: Replace asks for one, and says nothing is kept.
		"github":  {"Archived and no longer maintained", "opens setup for GitHub's own server, where you enter your token.", "github", replace, true, 4},
		"zen":     nil, // a custom server that shares the name
		"old-zen": nil, // disabled: it does not run
		"serena":  {"Shared by all your projects", "switches to a pinned Serena that runs one copy per project.", "serena", replace, false, 5},
		"stripe":  nil, // the catalog's own entry
	}, got)
	assert.Equal(t, reliantv1.MCPAttentionSeverity_MCP_ATTENTION_SEVERITY_CRITICAL, servers["postgres"].GetAttention().GetSeverity())
	assert.Contains(t, servers["postgres"].GetAttention().GetSetupNote(), "DBHub")

	// GetServer says the same.
	resp, err := p.svc.GetServer(userCtx(), connect.NewRequest(&reliantv1.GetServerRequest{ProjectId: "p-1", Name: "linear"}))
	require.NoError(t, err)
	assert.Equal(t, "Searches hang", resp.Msg.GetServer().GetAttention().GetReason())
}

// Remove (UninstallServer) deletes a server from every scope it is in, a
// Global copy hidden behind the project's included, and each copy's stored
// credentials. Its note says so.
func TestListServers_RemoveNoteSaysWhatUninstallDeletes(t *testing.T) {
	t.Parallel()
	withKey := map[string]string{"OPENAI_API_KEY": "sk-0123456789abcdef", "DEFAULT_MODEL": "auto"}
	referenceOnly := map[string]string{"OPENAI_API_KEY": "${OPENAI_API_KEY}", "DEFAULT_MODEL": "auto"}
	for name, tt := range map[string]struct {
		scopes map[string]map[string]mcp.MCPServerConfig
		want   string
	}{
		"in the project, no key": {
			scopes: map[string]map[string]mcp.MCPServerConfig{"project": {"zen": oldZen(map[string]string{"DEFAULT_MODEL": "auto"})}},
			want:   "deletes it from this project.",
		},
		"in the project, a key that is only a reference": {
			scopes: map[string]map[string]mcp.MCPServerConfig{"local": {"zen": oldZen(referenceOnly)}},
			want:   "deletes it from this project.",
		},
		"in Global, with a key": {
			scopes: map[string]map[string]mcp.MCPServerConfig{"user": {"zen": oldZen(withKey)}},
			want:   "deletes it from Global, so your other projects lose it too. It also deletes your saved key.",
		},
		"in the project, a Global copy with a key hidden behind it": {
			scopes: map[string]map[string]mcp.MCPServerConfig{
				"user":    {"zen": oldZen(withKey)},
				"project": {"zen": oldZen(nil)},
			},
			want: "deletes it from this project and from Global, so your other projects lose it too. It also deletes your saved key.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			servers, _ := newAttentionProject(t, tt.scopes).list(t)
			a := servers["zen"].GetAttention()
			require.NotNil(t, a)
			assert.Equal(t, reliantv1.MCPAttentionFix_MCP_ATTENTION_FIX_REMOVE, a.GetFix())
			assert.Equal(t, "Crashes when it starts", a.GetReason())
			assert.Equal(t, tt.want, a.GetFixNote())
		})
	}
}

// Replace installs the replacement under the server's own name in the scope
// it is listed from, and the stored key carries over though the browser only
// ever held it masked.
func TestReplace_KeepsTheScopeAndTheStoredKey(t *testing.T) {
	t.Parallel()
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{
		"local": {"linear": oldLinear(map[string]string{"LINEAR_API_KEY": linearKey})},
	})
	servers, wire := p.list(t)
	require.NotContains(t, wire, linearKey)
	linear := servers["linear"]
	require.Equal(t, reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT_LOCAL, linear.GetScope())

	resp := p.install(t, "linear", linear.GetScope(), replaceConfig(t, linear))
	require.True(t, resp.Success, resp.Message)

	written, scope := p.lastWritten(t, "linear")
	assert.Equal(t, "local", scope)
	assert.Equal(t, "https://mcp.linear.app/mcp", written.URL)
	assert.Equal(t, map[string]string{"LINEAR_API_KEY": linearKey}, written.Env)

	after, _ := p.list(t)
	assert.Nil(t, after["linear"].GetAttention(), "the replacement needs no attention")
	assert.Equal(t, "linear", after["linear"].GetRecommendedName())
}

// A renamed install is replaced under its own name, and still gets what the
// entry brings: Serena's dirScoped, which is the point of replacing it.
func TestReplace_RenamedInstallGetsTheEntrysDirScoped(t *testing.T) {
	t.Parallel()
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{
		"project": {"code-index": oldSerena()},
	})
	servers, _ := p.list(t)
	server := servers["code-index"]
	require.Equal(t, "serena", server.GetAttention().GetReplacement())

	resp := p.install(t, "code-index", server.GetScope(), replaceConfig(t, server))
	require.True(t, resp.Success, resp.Message)
	written, _ := p.lastWritten(t, "code-index")
	assert.True(t, written.DirScoped)
	assert.Contains(t, written.Args, "serena-agent==2.1.0")
}

// postgres' replacement reads a new key, DSN, which nothing stored carries
// over to: Replace asks for it, and an install without it is refused before
// anything changes.
func TestReplace_PostgresAsksForADSN(t *testing.T) {
	t.Parallel()
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{
		"project": {"postgres": oldPostgres(map[string]string{"POSTGRES_CONNECTION_STRING": "postgresql://u:secret@db/app"})},
	})
	servers, _ := p.list(t)
	server := servers["postgres"]
	require.True(t, server.GetAttention().GetNeedsSetup())

	resp := p.install(t, "postgres", server.GetScope(), replaceConfig(t, server))
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Message, "missing required configuration value: DSN")
	p.mu.Lock()
	assert.Empty(t, p.writes, "a refused replace writes nothing")
	p.mu.Unlock()

	resp = p.install(t, "postgres", server.GetScope(), catalogConfig(t, "postgres", "DSN=postgresql://ro:pw@db/app"))
	require.True(t, resp.Success, resp.Message)
	written, _ := p.lastWritten(t, "postgres")
	assert.Equal(t, map[string]string{"DSN": "postgresql://ro:pw@db/app"}, written.Env)
}

// A replacement that does not start puts the old server back as it was, in
// its scope, and starts it again.
func TestReplace_ThatFailsToStartRestoresTheOldServer(t *testing.T) {
	t.Parallel()
	old := oldLinear(map[string]string{"LINEAR_API_KEY": linearKey})
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{"project": {"linear": old}})
	var starts []string
	p.startErr = func(cfg map[string]any) string {
		url, _ := cfg["url"].(string)
		starts = append(starts, url)
		if url != "" {
			return "401 Unauthorized"
		}
		return ""
	}
	servers, _ := p.list(t)
	resp := p.install(t, "linear", servers["linear"].GetScope(), replaceConfig(t, servers["linear"]))
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Message, "the old one was put back")

	written, scope := p.lastWritten(t, "linear")
	assert.Equal(t, "project", scope)
	assert.Equal(t, old.Command, written.Command)
	assert.Equal(t, old.Args, written.Args)
	assert.Equal(t, old.Env, written.Env)
	p.mu.Lock()
	assert.Equal(t, []string{"https://mcp.linear.app/mcp", ""}, starts, "the replacement was tried, then the old server started again")
	p.mu.Unlock()

	after, _ := p.list(t)
	assert.Equal(t, "Searches hang", after["linear"].GetAttention().GetReason(), "the old server is still there, still flagged")
}

// Closing the page while the replacement starts does not cut the Replace
// short: the caller is gone, and the old server is still put back.
func TestReplace_ThatFailsAfterTheCallerLeftStillRestoresTheOldServer(t *testing.T) {
	t.Parallel()
	old := oldLinear(map[string]string{"LINEAR_API_KEY": linearKey})
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{"project": {"linear": old}})
	servers, _ := p.list(t)
	ctx, leave := context.WithCancel(userCtx())
	defer leave()
	var starts []string
	p.startErr = func(cfg map[string]any) string {
		url, _ := cfg["url"].(string)
		starts = append(starts, url)
		leave()
		if url != "" {
			return "401 Unauthorized"
		}
		return ""
	}
	resp, err := p.svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
		ProjectId: "p-1", Name: "linear", Scope: servers["linear"].GetScope(), Config: replaceConfig(t, servers["linear"]),
	}))
	require.NoError(t, err)
	assert.Contains(t, resp.Msg.GetMessage(), "the old one was put back")

	written, _ := p.lastWritten(t, "linear")
	assert.Equal(t, old.Args, written.Args, "on the machine")
	after, _ := p.list(t)
	assert.Equal(t, "Searches hang", after["linear"].GetAttention().GetReason(), "in the stored snapshot")
	p.mu.Lock()
	defer p.mu.Unlock()
	assert.Equal(t, []string{"https://mcp.linear.app/mcp", ""}, starts, "the old server was started again")
}

// An install over a server that needs no attention keeps today's behaviour:
// saved even when it does not start, so the user can fix and restart it.
func TestInstall_OverAnyOtherServerIsNotRolledBack(t *testing.T) {
	t.Parallel()
	p := newAttentionProject(t, map[string]map[string]mcp.MCPServerConfig{
		"project": {"tool": {Command: "my-tool", Type: "stdio"}},
	})
	p.startErr = func(map[string]any) string { return "exited" }
	resp := p.install(t, "tool", reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT, &reliantv1.MCPServerConfig{Command: "my-tool-v2"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Message, "Server configuration saved, but failed to start")
	written, _ := p.lastWritten(t, "tool")
	assert.Equal(t, "my-tool-v2", written.Command)
}
