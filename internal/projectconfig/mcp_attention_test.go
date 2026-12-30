package projectconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shippedForms are the configs older catalogs installed (recommended-mcps.yaml
// up to release v1.82.0, 19dbff49f; its earlier forms are the same commands),
// by the rule each one needs attention under.
var shippedForms = map[string]MCPServer{
	"postgres": {Command: "bash", Args: []string{"-lc", `npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"`},
		Env: []string{"POSTGRES_CONNECTION_STRING=postgresql://u:p@db/app"}, Type: MCPStdio},
	"linear": {Command: "npx", Args: []string{"-y", "linear-mcp-server"}, Env: []string{"LINEAR_API_KEY=lin_api_x"}, Type: MCPStdio},
	"zen": {Command: "uvx", Args: []string{"--from", "git+https://github.com/BeehiveInnovations/zen-mcp-server.git", "pal-mcp-server"},
		Env: []string{"DISABLED_TOOLS=analyze,refactor,testgen,secaudit,docgen,tracer", "DEFAULT_MODEL=auto"}, Type: MCPStdio},
	"sqlite": {Command: "bash", Args: []string{"-lc", `uvx mcp-server-sqlite --db-path "$SQLITE_DB_PATH"`}, Type: MCPStdio},
	"github": {Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"}, Env: []string{"GITHUB_PERSONAL_ACCESS_TOKEN=ghp_x"}, Type: MCPStdio},
	"serena": {Command: "uvx", Args: []string{"--from", "git+https://github.com/oraios/serena", "serena", "start-mcp-server"}, Type: MCPStdio},
}

func ruleID(server MCPServer) string {
	rule, _ := MCPAttentionFor(server)
	if rule == nil {
		return ""
	}
	return rule.ID
}

func TestMCPAttention_EveryShippedFormIsFlagged(t *testing.T) {
	t.Parallel()
	for id, server := range shippedForms {
		assert.Equal(t, id, ruleID(server), "%s as an older catalog installed it", id)
		// The name a server is installed under plays no part: a renamed
		// install of the same command is flagged the same.
		server.Type = "" // an older mcp.json may leave the transport out
		assert.Equal(t, id, ruleID(server), "%s with no transport written", id)
	}
}

// A pin to a release broken the same way is flagged; a pin the evidence does
// not cover is not.
func TestMCPAttention_PinnedForms(t *testing.T) {
	t.Parallel()
	npx := func(pkg string) MCPServer { return MCPServer{Command: "npx", Args: []string{"-y", pkg}} }
	bash := func(script string) MCPServer { return MCPServer{Command: "bash", Args: []string{"-lc", script}} }
	for _, tt := range []struct {
		server MCPServer
		want   string
	}{
		{npx("linear-mcp-server@0.1.0"), "linear"},
		{npx("linear-mcp-server@latest"), "linear"},
		{npx("linear-mcp-server@0.2.0"), ""},
		{npx("@modelcontextprotocol/server-github@2025.4.8"), "github"},
		{npx("@modelcontextprotocol/server-github@0.6.2"), "github"},
		{bash(`npx -y @modelcontextprotocol/server-postgres@0.6.2 "$POSTGRES_CONNECTION_STRING"`), "postgres"},
		{bash(`npx -y @modelcontextprotocol/server-postgres@0.1.0 "$POSTGRES_CONNECTION_STRING"`), ""},
		{bash(`uvx mcp-server-sqlite==2025.4.25 --db-path "$SQLITE_DB_PATH"`), "sqlite"},
		{bash(`uvx mcp-server-sqlite==0.6.2 --db-path "$SQLITE_DB_PATH"`), ""},
		{MCPServer{Command: "uvx", Args: []string{"--from", "git+https://github.com/oraios/serena@v0.1.4", "serena", "start-mcp-server"}}, "serena"},
		{MCPServer{Command: "uvx", Args: []string{"--from", "git+https://github.com/oraios/serena.git", "serena", "start-mcp-server"}}, "serena"},
	} {
		assert.Equal(t, tt.want, ruleID(tt.server), "%s %v", tt.server.Command, tt.server.Args)
	}
}

// What a user changed is theirs: a different command, extra arguments, another
// transport, or the flag the rule is about.
func TestMCPAttention_CustomServersAreNotFlagged(t *testing.T) {
	t.Parallel()
	for name, server := range map[string]MCPServer{
		"a custom server named postgres":    {Command: "my-postgres-mcp", Args: []string{"--read-only"}},
		"a custom http server named linear": {Type: MCPHTTP, URL: "https://linear.internal.example.com/mcp"},
		"linear with an extra flag":         {Command: "npx", Args: []string{"-y", "linear-mcp-server", "--timeout", "30"}},
		"zen with the mcp<2 workaround": {Command: "uvx", Args: []string{"--with", "mcp<2", "--from",
			"git+https://github.com/BeehiveInnovations/zen-mcp-server.git", "pal-mcp-server"}},
		"postgres given its URL directly": {Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://u@db/app"}},
		"serena saved dirScoped": {Command: "uvx", Args: []string{"--from", "git+https://github.com/oraios/serena", "serena", "start-mcp-server"},
			DirScoped: true},
		"the old command over sse": {Type: MCPSse, Command: "npx", Args: []string{"-y", "linear-mcp-server"}},
	} {
		assert.Empty(t, ruleID(server), name)
	}
}

// What the catalog installs today is never flagged, and each replacement the
// table names is an entry of the catalog.
func TestMCPAttention_TheCatalogNeverMatches(t *testing.T) {
	t.Parallel()
	catalog, err := LoadRecommendedMCPs()
	require.NoError(t, err)
	entries := map[string]RecommendedMCP{}
	for _, entry := range catalog.Recommended {
		entries[entry.Name] = entry
		assert.Empty(t, ruleID(entry.Config.ToMCPServer()), "the %s entry", entry.Name)
	}
	for _, rule := range MCPAttentionRules() {
		if rule.Replacement != "" {
			entry, ok := entries[rule.Replacement]
			assert.True(t, ok, "%s is replaced by %q, which the catalog lacks", rule.ID, rule.Replacement)
			assert.NotEmpty(t, rule.ReplaceNote, rule.ID)
			for _, field := range entry.ConfigFields {
				if field.Required {
					// Replace opens setup when the setting has no stored value.
					assert.NotEmpty(t, rule.SetupReplaceNote, rule.ID)
					assert.NotEmpty(t, rule.KeptNote, rule.ID)
				}
			}
		}
		assert.NotEmpty(t, rule.Reason, rule.ID)
		assert.NotEmpty(t, rule.Detail, rule.ID)
	}
}

// Worst first: the read-only bypass outranks everything; the archived github
// server, which still works, comes after every server that fails.
func TestMCPAttention_Order(t *testing.T) {
	t.Parallel()
	var order []string
	for _, rule := range MCPAttentionRules() {
		order = append(order, rule.ID)
	}
	assert.Equal(t, []string{"postgres", "linear", "zen", "sqlite", "github", "serena"}, order)
	rule, _ := MCPAttentionFor(shippedForms["postgres"])
	assert.Equal(t, MCPAttentionCritical, rule.Severity)
}

func TestMCPRemoveNote(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "deletes it from this project.", MCPRemoveNote(true, false, 0))
	assert.Equal(t, "deletes it from Global, so your other projects lose it too.", MCPRemoveNote(false, true, 0))
	assert.Equal(t, "deletes it from this project and from Global, so your other projects lose it too. It also deletes your saved key.",
		MCPRemoveNote(true, true, 1))
	assert.Equal(t, "deletes it from this project. It also deletes your saved keys.", MCPRemoveNote(true, false, 2))
}
