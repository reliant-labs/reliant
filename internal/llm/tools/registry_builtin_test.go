// Copyright (c) 2026 Reliant Labs
package tools

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/mcp"
)

// A daemon lists the built-in tools only, without the integration catalog. That
// is right as long as every action runs on the server.
func TestIntegrationsRunOnTheServer(t *testing.T) {
	cat, err := catalog.Builtin()
	require.NoError(t, err)
	for _, m := range cat.Manifests() {
		for _, a := range m.GetActions() {
			assert.Equal(t, manifest.PlacementServer, a.GetPlacement(),
				"%s/%s: no daemon would offer this action, because a daemon does not load the integration catalog. "+
					"Use `placement: server`. If it has to run on the user's machine, first make ListAvailableToolsForPlacement "+
					"(internal/llm/tools/factory.go) list the integrations' tools for the daemon again.", m.GetId(), a.GetId())
		}
	}
}

// A lookup asks for the built-in tools first, and takes a name with the MCP
// prefix for no integration's. Both hold only while no integration's tool has
// such a name.
func TestIntegrationToolsHaveNamesOfTheirOwn(t *testing.T) {
	seen := map[string]bool{}
	for _, def := range builtinToolDefinitions() {
		assert.False(t, seen[def.Name], "two built-in tools are named %s", def.Name)
		seen[def.Name] = true
	}
	for _, def := range integrationToolDefinitions() {
		assert.False(t, seen[def.Name], "the integration tool %s has the name of another tool; give it a tool.name of its own", def.Name)
		assert.False(t, strings.HasPrefix(def.Name, MCPToolPrefix), "the integration tool %s has the prefix of MCP tools; give it a tool.name without it", def.Name)
		seen[def.Name] = true
	}
}

// Every answer that asks for the built-in tools first is the one the whole
// registry gives, for every tool.
func TestLookupsAgreeWithTheWholeRegistry(t *testing.T) {
	registry := GetToolRegistry()
	require.Greater(t, len(registry), len(builtinToolDefinitions()), "the registry has the integrations' tools")
	for i, def := range builtinToolDefinitions() {
		require.Equal(t, def.Name, registry[i].Name, "the registry starts with the built-in tools, in order")
	}
	f := NewToolsFactory(&ToolsOptions{})

	for _, location := range []Placement{"", PlacementServer, PlacementDaemon} {
		var want []string
		for _, def := range registry {
			if location == "" || def.Placement.RunsAt(location) {
				want = append(want, def.Name)
			}
		}
		assert.Equal(t, want, f.ListAvailableToolsForPlacement(location), "the tools at %q, in order", location)
	}
	for _, def := range registry {
		got, ok := toolDefinition(def.Name)
		require.True(t, ok, def.Name)
		assert.Equal(t, [3]any{def.Name, def.Placement, def.Tags}, [3]any{got.Name, got.Placement, got.Tags})
		assert.Equal(t, def.Preemptable, IsPreemptable(def.Name), def.Name)
		wantFeature, wantGated := builtinFeatureGated()[def.Name]
		feature, gated := FeatureGate(def.Name)
		assert.Equal(t, wantFeature, feature, def.Name)
		assert.Equal(t, wantGated, gated, def.Name)
		if tool := f.GetToolByName(def.Name, nil); assert.NotNil(t, tool, def.Name) {
			assert.Equal(t, def.Name, tool.Name())
		}
	}

	// A name of no registry tool: unknown, or an MCP server's.
	const mcpTool = MCPToolPrefix + "serena__find_symbol"
	runtime := &listingRuntime{}
	runtime.set("", map[string][]mcp.Tool{"serena": {{Name: "find_symbol"}}})
	for _, name := range []string{"", "no_such_tool", mcpTool, MCPToolPrefix + "serena__no_such_tool"} {
		_, ok := toolDefinition(name)
		assert.False(t, ok, "%q is no registry tool", name)
		assert.False(t, IsPreemptable(name), name)
		_, wantGated := builtinFeatureGated()[name]
		assert.False(t, wantGated, name)
		feature, gated := FeatureGate(name)
		assert.False(t, gated, name)
		assert.Empty(t, feature, name)
		assert.Nil(t, f.GetToolByName(name, nil), name)
		if tool := f.GetToolByName(name, runtime); name != mcpTool {
			assert.Nil(t, tool, name)
		} else if assert.NotNil(t, tool, name) {
			assert.Equal(t, name, tool.Name())
		}
	}
}
