// Copyright (c) 2026 Reliant Labs
package tools

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The deprecation tests retire a real REST Gmail tool for their length, the
// way the Gmail manifest retires its REST agent tools in favour of Google's
// Gmail MCP. A sibling Gmail tool that is not deprecated shows that only the
// deprecated one leaves the group.
const (
	deprecatedTestTool  = "gmail__message_send"
	deprecatedTestText  = "Use gmail__send_message."
	deprecatedTestPeer  = "gmail__attachment_get"
	deprecatedTestOwner = "gmail"
)

func deprecateTestTool(t *testing.T) {
	t.Helper()
	registry := registryIndex()
	require.Contains(t, registry, deprecatedTestTool)
	require.Contains(t, registry, deprecatedTestPeer)
	DeprecateToolForTest(t, deprecatedTestTool, deprecatedTestText)
	require.Equal(t, deprecatedTestText, DeprecatedTool(deprecatedTestTool))
}

// A tag or a glob, "*" included, is a group: it no longer reaches a
// deprecated tool. A name still does, and an exclusion removes what it always
// removed.
func TestDeprecatedTool_LeavesEveryGroupKeepsItsName(t *testing.T) {
	deprecateTestTool(t)

	for _, tc := range []struct {
		filter []string
		want   bool
	}{
		{[]string{"tag:integration"}, false},
		{[]string{"gmail__*"}, false},
		{[]string{"*"}, false},
		{[]string{deprecatedTestTool}, true},
		{[]string{"tag:integration", deprecatedTestTool}, true},
		{[]string{deprecatedTestTool, "!tag:integration"}, false},
		{[]string{deprecatedTestTool, "!gmail__*"}, false},
	} {
		expanded := ExpandToolFilter(tc.filter, nil)
		assert.Equal(t, tc.want, containsName(expanded, deprecatedTestTool), "%v", tc.filter)
		if !tc.want && !strings.HasPrefix(tc.filter[len(tc.filter)-1], "!") {
			assert.Contains(t, expanded, deprecatedTestPeer, "%v still reaches the tools that are not deprecated", tc.filter)
		}
	}
}

// loadable_tools: ["*"] reaches every tool but a deprecated one; a name beside
// it makes that one loadable, and the set records it in Loadable so an
// execute_tools reading the wire agrees.
func TestDeprecatedTool_LoadableAllNeedsTheName(t *testing.T) {
	deprecateTestTool(t)
	usable := map[string]bool{deprecatedTestOwner: true}

	t.Run("star alone", func(t *testing.T) {
		access := ResolveToolAccess(nil, []string{LoadableWildcard}, nil)
		assert.False(t, access.CanLoad(deprecatedTestTool))
		assert.True(t, access.CanLoad(deprecatedTestPeer))
		assert.Contains(t, ReachedGatedIntegrations(access), deprecatedTestOwner, "its other tools still reach Gmail")

		caps := ResolveCapabilities(CapabilityInputs{
			Access: access, Permission: PermissionMutating, UsableIntegrations: usable,
			Grants: []string{deprecatedTestTool},
		})
		assert.True(t, caps.LoadableAll)
		assert.Empty(t, caps.Loadable)
		assert.False(t, caps.Offers(deprecatedTestTool), "a grant is bounded by what the declaration may load")
		assert.False(t, caps.CanLoad(deprecatedTestTool))
		assert.True(t, caps.CanLoad(deprecatedTestPeer))
		assert.NotContains(t, caps.Deferred(), deprecatedTestTool)
		assert.Contains(t, caps.Deferred(), deprecatedTestPeer)
		assert.False(t, caps.Searchable(deprecatedTestTool))
		assert.NotContains(t, searchResultNames(SearchTools("gmail", caps)), deprecatedTestTool)
		assert.Contains(t, searchResultNames(SearchTools("gmail", caps)), deprecatedTestPeer)
		assert.Contains(t, caps.LoadRefusal(deprecatedTestTool), deprecatedTestText)
		assert.Contains(t, caps.Explain(deprecatedTestTool), deprecatedTestText)
	})

	t.Run("star and the name", func(t *testing.T) {
		access := ResolveToolAccess(nil, []string{LoadableWildcard, deprecatedTestTool}, nil)
		assert.True(t, access.CanLoad(deprecatedTestTool))
		assert.Contains(t, access.Named, deprecatedTestTool)

		caps := ResolveCapabilities(CapabilityInputs{Access: access, Permission: PermissionMutating, UsableIntegrations: usable})
		assert.True(t, caps.LoadableAll)
		assert.Equal(t, []string{deprecatedTestTool}, caps.Loadable)
		assert.True(t, caps.CanLoad(deprecatedTestTool))
		assert.Contains(t, caps.Deferred(), deprecatedTestTool, "a tool the declaration names is advertised")
		assert.Contains(t, searchResultNames(SearchTools("gmail", caps)), deprecatedTestTool)
		assert.True(t, CapabilitiesFromProto(caps.Proto()).CanLoad(deprecatedTestTool), "the wire carries the name")
	})

	t.Run("an explicit list", func(t *testing.T) {
		assert.False(t, ResolveToolAccess(nil, []string{"tag:integration"}, nil).CanLoad(deprecatedTestTool))
		assert.True(t, ResolveToolAccess(nil, []string{deprecatedTestTool}, nil).CanLoad(deprecatedTestTool))
	})

	t.Run("preloaded by name", func(t *testing.T) {
		caps := ResolveCapabilities(CapabilityInputs{
			Access:     ResolveToolAccess([]string{deprecatedTestTool}, []string{LoadableWildcard}, nil),
			Permission: PermissionMutating, UsableIntegrations: usable,
		})
		assert.True(t, caps.Offers(deprecatedTestTool))
	})
}

// load_tool refuses a deprecated tool the declaration does not name, naming
// the replacement so the model goes there; tag:integration skips it.
func TestDeprecatedTool_LoadToolPointsAtTheReplacement(t *testing.T) {
	deprecateTestTool(t)
	tool := &loadToolTool{}
	ctx := newLoadToolTestCtx(t, PermissionMutating)

	resp, err := tool.Execute(ctx, LoadToolParams{Name: deprecatedTestTool})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "deprecated")
	assert.Contains(t, resp.Content, deprecatedTestText)

	resp, err = tool.Execute(ctx, LoadToolParams{Name: "tag:integration"})
	require.NoError(t, err)
	assert.False(t, resp.IsError, resp.Content)
	assert.NotContains(t, resp.Content, deprecatedTestTool)
	assert.NotContains(t, resp.Metadata, deprecatedTestTool)
	assert.Contains(t, resp.Content, deprecatedTestPeer)

	resp, err = tool.Execute(ctx, LoadToolParams{Query: "gmail"})
	require.NoError(t, err)
	assert.NotContains(t, resp.Content, deprecatedTestTool)
	assert.Contains(t, resp.Content, deprecatedTestPeer)
}

func searchResultNames(results []ToolSearchResult) []string {
	names := make([]string, len(results))
	for i, r := range results {
		names[i] = r.Name
	}
	return names
}
