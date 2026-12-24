// Copyright (c) 2025 Reliant Labs

package catalog_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

const scopeGmailModify = "https://www.googleapis.com/auth/gmail.modify"

// gmailRESTTools are the tools Gmail's agents had before the move to Google's
// Gmail MCP server. Their names are a public surface (saved workflows name
// them), so they stay registered, deprecated.
var gmailRESTTools = []string{
	"gmail__message_send", "gmail__draft_create", "gmail__message_list", "gmail__message_get",
	"gmail__thread_get", "gmail__label_list", "gmail__sendas_list",
}

// Gmail's agent tools are Google's Gmail MCP server's, on the gmail
// connection itself (its own grant, now with gmail.modify), with the token
// pinned to the MCP host too. Every REST action, the trigger and their tool
// names stay; the REST tools are deprecated, attachment.get is not.
func TestGmailManifestAddsTheMcpTools(t *testing.T) {
	m := builtinManifest(t, "gmail")
	conn := m.GetConnection()
	assert.Nil(t, conn.GetUse(), "the existing gmail connection, not the shared google one")
	o, ok := manifest.Method(conn, manifest.AuthOAuth2)
	require.True(t, ok)
	assert.Contains(t, o.GetOauth2().GetScopes(), scopeGmailModify)
	for _, s := range []string{"gmail.send", "gmail.compose", "gmail.readonly"} {
		assert.Contains(t, o.GetOauth2().GetScopes(), "https://www.googleapis.com/auth/"+s, "scopes are only ever added")
	}
	assert.Contains(t, conn.GetAllowedHosts(), "gmailmcp.googleapis.com")

	b := m.GetMcp()
	require.NotNil(t, b)
	assert.Equal(t, "https://gmailmcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.ElementsMatch(t, []string{"create_filter", "apply_sensitive_message_label", "apply_sensitive_thread_label"}, b.GetExclude())

	var derived, rest []string
	for _, a := range m.GetActions() {
		if manifest.AgentOnly(m, a) {
			assertDerived(t, m, a)
			assert.Empty(t, a.GetTool().GetDeprecated(), a.GetId())
			derived = append(derived, a.GetMcpTool())
			continue
		}
		rest = append(rest, a.GetId())
	}
	assert.Len(t, derived, len(b.GetSnapshot())-len(b.GetExclude()))
	assert.NotContains(t, derived, "create_filter", "create_filter needs gmail.settings.basic, which is not requested")
	assert.Equal(t, []string{
		"message.send", "draft.create", "message.list", "message.get", "thread.get", "label.list", "sendas.list", "attachment.get",
	}, rest, "every REST action stays, for workflow nodes, the trigger and GTM")
	require.Len(t, m.GetTriggers(), 1)
	assert.Equal(t, "message.received", m.GetTriggers()[0].GetId())

	for _, a := range m.GetActions() {
		name := manifest.ToolName(m, a)
		switch {
		case slices.Contains(gmailRESTTools, name):
			assert.True(t, a.GetTool().GetExpose(), "%s stays registered", name)
			assert.NotEmpty(t, a.GetTool().GetDeprecated(), "%s is deprecated in favour of the MCP tools", name)
		case name == "gmail__attachment_get":
			assert.Empty(t, a.GetTool().GetDeprecated(), "nothing on the MCP server downloads attachments")
		}
	}

	// The REST actions still resolve as workflow nodes; the MCP ones never do.
	_, err := catalog.MustBuiltin().ResolveStep("gmail/message.send@1")
	require.NoError(t, err)
	_, err = catalog.MustBuiltin().ResolveStep("gmail/send_message@1")
	var agentOnly *catalog.AgentOnlyError
	require.ErrorAs(t, err, &agentOnly)
}

// Every Gmail MCP tool that carries attachments takes a chat attachment_id
// or a file path in each item where Google takes base64 content, so the
// model never handles file bytes; filename and mimeType stay optional
// overrides.
func TestGmailMcpAttachmentsAreByReference(t *testing.T) {
	m := builtinManifest(t, "gmail")
	for _, tool := range []string{"send_message", "create_draft", "update_draft", "reply", "forward"} {
		t.Run(tool, func(t *testing.T) {
			a := action(t, m, tool)
			props, _ := a.GetParams().AsMap()["properties"].(map[string]any)
			attachments, _ := props["attachments"].(map[string]any)
			require.NotNil(t, attachments, "the vendor's attachments param")
			items, _ := attachments["items"].(map[string]any)
			require.NotNil(t, items)
			itemProps, _ := items["properties"].(map[string]any)
			assert.NotContains(t, itemProps, "content", "the model never sends base64 bytes")
			assert.Contains(t, itemProps, manifest.McpAttachmentDefaultParam)
			assert.Contains(t, itemProps, "path", "a file on the chat's machine, in place of an attachment id")
			assert.Contains(t, itemProps, "filename")
			assert.Contains(t, itemProps, "mimeType")
			assert.NotContains(t, items, "required", "one of attachment_id and path, so neither alone")

			snap, ok := manifest.McpSnapshotTool(m, tool)
			require.True(t, ok)
			defs, _ := snap.GetInputSchema().AsMap()["$defs"].(map[string]any)
			vendor, _ := defs["Attachment"].(map[string]any)
			vendorProps, _ := vendor["properties"].(map[string]any)
			assert.Contains(t, vendorProps, "content", "the snapshot is never rewritten")
		})
	}
}
