// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
)

// gtmCaps resolves a node's set for a GTM-entitled owner.
func gtmCaps(preloaded, loadable []string, unattended bool) *Capabilities {
	return ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess(preloaded, loadable, nil),
		Permission:       PermissionMutating,
		Unattended:       unattended,
		EntitledFeatures: map[string]bool{string(featuregate.GTM): true},
	})
}

// An unattended run reaches send_gtm_email only when its step NAMES the tool.
// Swept in by tag:gtm, a glob or "*", it is not offered, cannot be loaded or
// found, and a call is refused with the reason. The workflow previews only
// offered calls, so no auto-send rule is ever evaluated for such a call, not
// even one that covers the item (runtime's
// TestSendGtmEmailNeedsACardUnlessARuleCoversIt, and execute_tools'
// TestCapabilityRefusal_UnattendedGtmSendNeedsTheToolNamed).
func TestSendGtmEmail_UnattendedRunMustNameTheTool(t *testing.T) {
	t.Parallel()
	require.Contains(t, UnattendedWithholding(ToolSendGtmEmail), "unattended runs can't send GTM emails")

	for _, decl := range []struct{ preloaded, loadable []string }{
		{[]string{"tag:gtm"}, nil},
		{[]string{"*"}, nil},
		{[]string{"send_*"}, nil},
		{[]string{ToolView}, []string{LoadableWildcard}},
		{[]string{"tag:gtm"}, []string{"tag:gtm", LoadableWildcard}},
	} {
		attended := gtmCaps(decl.preloaded, decl.loadable, false)
		assert.True(t, attended.Offers(ToolSendGtmEmail) || attended.CanLoad(ToolSendGtmEmail), "a person's turn reaches it through %v", decl)

		caps := gtmCaps(decl.preloaded, decl.loadable, true)
		assert.False(t, caps.Offers(ToolSendGtmEmail), "%v", decl)
		assert.False(t, caps.CanLoad(ToolSendGtmEmail), "%v", decl)
		assert.NotContains(t, caps.Deferred(), ToolSendGtmEmail, "%v", decl)
		assert.False(t, caps.Searchable(ToolSendGtmEmail), "%v", decl)
		assert.Contains(t, caps.Explain(ToolSendGtmEmail), "unattended runs can't send GTM emails", "%v", decl)
		assert.Contains(t, caps.Explain(ToolSendGtmEmail), "Nobody is attending this run", "%v", decl)
		assert.Empty(t, caps.UnattendedOptIn, "%v names nothing", decl)
	}

	t.Run("load_tool cannot reach it by tag or by name", func(t *testing.T) {
		t.Parallel()
		caps := gtmCaps([]string{ToolView}, []string{LoadableWildcard}, true)
		resp, err := (&loadToolTool{}).Execute(toolCtxWithCaps(t, caps), LoadToolParams{Name: "tag:gtm"})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
		loaded := grantsOf(t, resp)
		assert.NotEmpty(t, loaded, "the other GTM tools load")
		assert.NotContains(t, loaded, ToolSendGtmEmail)

		resp, err = (&loadToolTool{}).Execute(toolCtxWithCaps(t, caps), LoadToolParams{Name: ToolSendGtmEmail})
		require.NoError(t, err)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "unattended runs can't send GTM emails")
		assert.Empty(t, grantsOf(t, resp))
	})

	t.Run("named, it is the step's decision", func(t *testing.T) {
		t.Parallel()
		preloaded := gtmCaps([]string{ToolView, ToolSendGtmEmail}, nil, true)
		assert.True(t, preloaded.Offers(ToolSendGtmEmail))
		assert.Equal(t, []string{ToolSendGtmEmail}, preloaded.UnattendedOptIn)

		loadable := gtmCaps([]string{ToolView}, []string{ToolSendGtmEmail}, true)
		assert.True(t, loadable.CanLoad(ToolSendGtmEmail))
	})
}
