// Copyright (c) 2026 Reliant Labs
package tools

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An end user's run has a closed list of tools: one nobody has classed is
// withheld, and fails here until somebody does.
func TestEveryToolIsDecidedForEndUsers(t *testing.T) {
	t.Parallel()

	registered := map[string]bool{ToolSpawn: true}
	for _, def := range GetToolRegistry() {
		registered[def.Name] = true
	}
	for name := range registered {
		assert.NotEqual(t, endUserUndecided, endUserClass(name), "class %q for end users' runs (end_user.go)", name)
	}
	for name := range endUserToolClasses {
		assert.True(t, registered[name], "end_user.go classes %q, which is not a tool", name)
	}
}

// Every action that writes says which parameters fix where it writes, or is
// listed as having none, or is withheld.
func TestEveryWritingActionIsDecidedForEndUsers(t *testing.T) {
	t.Parallel()

	actions := toolActions()
	require.NotEmpty(t, actions)
	integrations := map[string]bool{}
	for name, action := range actions {
		integrations[action.integration] = true
		if !action.mutates || !endUserIntegrations[action.integration] {
			assert.False(t, endUserNoFixedTarget[name] && !action.mutates, "%q is listed as a write and does not write", name)
			continue
		}
		decided := 0
		for _, is := range []bool{len(action.targets) > 0, endUserNoFixedTarget[name], endUserWithheldWrites[name]} {
			if is {
				decided++
			}
		}
		assert.Equal(t, 1, decided, "%q writes: give it target_params in its manifest, or list it once in end_user.go", name)
	}
	for _, list := range []map[string]bool{endUserNoFixedTarget, endUserWithheldWrites} {
		for name := range list {
			assert.Contains(t, actions, name, "end_user.go lists %q, which is not an action", name)
		}
	}
	for id := range endUserIntegrations {
		assert.True(t, integrations[id], "end_user.go lists the integration %q, which has no action", id)
	}
}

// Every parameter a write's target is said to be is one the action takes: a
// misspelled one could never be fixed, or would fix nothing.
func TestEndUserTargetsAreParametersOfTheirAction(t *testing.T) {
	t.Parallel()

	registry := registryIndex()
	for name := range toolActions() {
		def, agentTool := registry[name]
		if !agentTool || len(endUserTargets(name)) == 0 {
			continue
		}
		properties := def.Factory(NewToolsFactory(&ToolsOptions{})).ParamSchema().Properties
		require.NotNil(t, properties, name)
		for _, target := range endUserTargets(name) {
			// The connection is chosen by a binding, not an argument.
			if target == "connection" {
				continue
			}
			_, ok := properties.Get(target)
			assert.True(t, ok, "%s: target_params names %q, which is not one of its parameters", name, target)
		}
	}
}

// endUserCaps resolves a node of an end user's run the way call_llm does, with
// the node's lists as written ones.
func endUserCaps(preloaded, loadable []string, written []string, params map[string][]string) *Capabilities {
	mcp := []string{"mcp__s__t"}
	return ResolveCapabilities(CapabilityInputs{
		Access:             ResolveToolAccess(preloaded, loadable, mcp),
		Permission:         PermissionOrchestrator,
		MCPTools:           mcp,
		UsableIntegrations: map[string]bool{"github": true},
		EndUserRun:         true,
		Written:            written,
		WrittenParams:      params,
	})
}

// A tool of the named class is offered only to the node that wrote its name
// and fixed what it writes: a tag, "*" and load_tool never reach it.
func TestResolveCapabilities_EndUserRunHasNamedToolsOnlyByName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{ToolListRuns, ToolNotify, "github__issue_get", "mcp__s__t"} {
		t.Run(name, func(t *testing.T) {
			byName := endUserCaps([]string{name}, nil, []string{name}, nil)
			assert.True(t, byName.Offers(name), "written by name")

			byStar := endUserCaps(nil, []string{LoadableWildcard}, []string{LoadableWildcard}, nil)
			assert.False(t, byStar.CanLoad(name), `"*" does not reach it`)
			assert.NotEmpty(t, byStar.LoadRefusal(name))
			assert.NotContains(t, byStar.Deferred(), name)

			unwritten := endUserCaps([]string{name}, []string{name}, nil, nil)
			assert.False(t, unwritten.Offers(name), "a name the node did not write itself")
			assert.False(t, unwritten.CanLoad(name))
			assert.Contains(t, unwritten.Explain(name), "exact name")

			// The same declarations in a run with no end user are as before.
			own := ResolveCapabilities(CapabilityInputs{
				Access: ResolveToolAccess([]string{name}, nil, []string{"mcp__s__t"}), Permission: PermissionOrchestrator, MCPTools: []string{"mcp__s__t"},
				UsableIntegrations: map[string]bool{"github": true},
			})
			assert.Equal(t, byName.Offers(name), own.Offers(name))
		})
	}
}

// A write that has a target is offered only when the node fixed every part of
// it.
func TestResolveCapabilities_EndUserRunWritesOnlyToAFixedTarget(t *testing.T) {
	t.Parallel()

	const name = "github__issue_create"
	written := []string{name}

	open := endUserCaps(written, nil, written, nil)
	assert.False(t, open.Offers(name))
	assert.Contains(t, open.Explain(name), "owner, repo")

	half := endUserCaps(written, nil, written, map[string][]string{name: {"owner"}})
	assert.False(t, half.Offers(name), "an owner alone does not say where the issue goes")

	fixed := endUserCaps(written, nil, written, map[string][]string{name: {"owner", "repo"}})
	assert.True(t, fixed.Offers(name))
}

// A request with no saved connection is fixed like any other: the agent writes
// an empty one.
func TestResolveCapabilities_EndUserRunHTTPRequestNeedsItsConnectionSaid(t *testing.T) {
	t.Parallel()

	const name = "http__request"
	written := []string{name}
	without := endUserCaps(written, nil, written, map[string][]string{name: {"url", "method"}})
	assert.False(t, without.Offers(name))
	assert.Contains(t, without.Explain(name), `connection: ""`)

	said := endUserCaps(written, nil, written, map[string][]string{name: {"url", "method", "connection"}})
	assert.True(t, said.Offers(name))
}

// Naming a tool no configuration gives does not give it, and is an error to
// report; a tag or "*" that reaches one is not.
func TestEndUserRun_ToolsNoNameGives(t *testing.T) {
	t.Parallel()

	for _, name := range []string{ToolRemember, ToolStartRun, ToolListSecrets, "cogny__call_integration_tool", "cogny__call_integration_write_tool"} {
		t.Run(name, func(t *testing.T) {
			caps := endUserCaps([]string{name}, []string{LoadableWildcard}, []string{name}, nil)
			assert.False(t, caps.Offers(name))
			assert.False(t, caps.CanLoad(name))
			assert.NotEmpty(t, EndUserNamingRefusal([]string{name}))
		})
	}
	assert.Empty(t, EndUserNamingRefusal([]string{ToolFetch, ToolView, ToolNotify, "github__issue_create"}))
	assert.False(t, endUserCaps([]string{ToolView}, nil, []string{ToolView}, nil).Offers(ToolView), "a machine tool")
	assert.True(t, endUserCaps([]string{ToolFetch}, nil, nil, nil).Offers(ToolFetch), "an open tool needs no name")
	assert.True(t, endUserCaps([]string{ToolAskUser}, nil, nil, nil).Offers(ToolWithdrawQuestion))
}

// The set reads back the same on the worker that executes the turn's calls.
func TestCapabilities_EndUserSetSurvivesTheWire(t *testing.T) {
	t.Parallel()

	caps := endUserCaps([]string{ToolNotify, ToolFetch}, nil, []string{ToolNotify}, nil)
	require.True(t, slices.Contains(caps.EndUserNamed, ToolNotify))
	back := CapabilitiesFromProto(caps.Proto())
	require.NotNil(t, back)
	assert.Equal(t, caps, back)
}

// A step may call what the workflow wrote: which tool, and every parameter that
// says where it writes. A parameter it leaves out, the step does not send.
func TestEndUserStepRefusal(t *testing.T) {
	t.Parallel()

	allowed := []struct {
		name      string
		call      bool
		unwritten []string
	}{
		{name: ToolFetch},
		{name: ToolFetch, unwritten: []string{"url"}},
		{name: "github__issue_create", call: true, unwritten: []string{"title", "body"}},
		{name: "linear__comment_create", call: true, unwritten: []string{"issueId", "body"}},
		{name: ToolStartRun, call: true, unwritten: []string{"message", "inputs"}},
	}
	for _, c := range allowed {
		assert.Empty(t, EndUserStepRefusal(c.name, c.call, c.unwritten), "%s %v", c.name, c.unwritten)
	}

	refused := []struct {
		name      string
		call      bool
		unwritten []string
	}{
		{name: "github__issue_create", call: false},
		{name: "github__issue_create", call: true, unwritten: []string{"repo"}},
		{name: "github__issue_get", call: false},
		{name: ToolStartRun, call: false},
		{name: ToolStartRun, call: true, unwritten: []string{"workflow"}},
		{name: ToolStartRun, call: true, unwritten: []string{"project_id"}},
		{name: ToolStartRun, call: true, unwritten: []string{"machine_id"}},
		{name: ToolRemember, call: true},
		{name: ShellToolName, call: true},
		{name: "cogny__call_integration_write_tool", call: true},
		{name: "not_a_tool", call: true},
	}
	for _, c := range refused {
		assert.NotEmpty(t, EndUserStepRefusal(c.name, c.call, c.unwritten), "%s %v", c.name, c.unwritten)
	}
}
