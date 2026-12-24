// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalogindex"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// get_integration_schema on a REST Gmail action whose agent tool is
// deprecated said only "Also available to agents as the gmail__draft_create
// tool", over a params schema with no attachments field. An agent read that
// as "Gmail cannot attach files" and gave up. The page now says the tool is
// deprecated, names the replacement, and says the replacement takes
// attachments and how to make one from a file.
func TestGetIntegrationSchema_ADeprecatedAgentToolNamesItsReplacementAndItsAttachments(t *testing.T) {
	f := NewToolsFactory(nil) // the embedded catalog
	for _, tc := range []struct {
		ref, tool    string
		replacements []string
	}{
		{ref: "gmail/draft.create@1", tool: "gmail__draft_create", replacements: []string{"gmail__create_draft"}},
		{ref: "gmail/message.send@1", tool: "gmail__message_send", replacements: []string{"gmail__send_message", "gmail__reply"}},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			resp := runDiscoveryTool(t, f.GetIntegrationSchema(), "u", GetIntegrationSchemaParams{Ref: tc.ref})
			require.False(t, resp.IsError, resp.Content)
			c := resp.Content
			assert.NotContains(t, c, "Also available to agents as the `"+tc.tool+"` tool.")
			assert.Contains(t, c, "## Agent tool: deprecated")
			assert.Contains(t, c, "The `"+tc.tool+"` agent tool is deprecated: Use ")
			assert.Contains(t, c, "A workflow action node still runs this ref")
			for _, r := range tc.replacements {
				assert.Contains(t, c, "- `"+r+"` replaces it and takes file attachments by attachment id (`attachments[].attachment_id`); attach_file turns a file on the machine into one.")
			}
		})
	}

	t.Run("a live tool says nothing of deprecation", func(t *testing.T) {
		resp := runDiscoveryTool(t, f.GetIntegrationSchema(), "u", GetIntegrationSchemaParams{Ref: "http/request@1"})
		require.False(t, resp.IsError, resp.Content)
		assert.Contains(t, resp.Content, "Also available to agents as the `http__request` tool.\n")
		assert.NotContains(t, resp.Content, "deprecated")
	})
}

// Every deprecated agent tool's text names only tools its integration has,
// and at least one live replacement, unless it is a tool with none (the text
// then says why). renderAgentTool reads the replacements from that text, so
// a deprecation that names none, or a typo, would quietly drop the pointer.
func TestDeprecatedAgentToolsNameAReplacement(t *testing.T) {
	// Deprecated with no replacement on purpose; the text explains it.
	noReplacement := map[string]bool{"gmail__sendas_list": true}

	idx, err := catalogindex.Builtin()
	require.NoError(t, err)
	svc := catalogindex.NewService(idx, nil, nil)
	q := catalogindex.Query{Kinds: []catalogindex.Kind{catalogindex.KindAction}, PageSize: catalogindex.MaxPageSize}
	checked := 0
	for {
		res, err := svc.Search(t.Context(), "", q)
		require.NoError(t, err)
		for _, h := range res.Hits {
			e := h.Entry
			tool := e.ToolName()
			deprecated := e.Action.GetTool().GetDeprecated()
			if tool == "" || deprecated == "" {
				continue
			}
			checked++
			tools := map[string]bool{}
			for _, a := range e.Manifest.GetActions() {
				tools[manifest.ToolName(e.Manifest, a)] = true
			}
			for _, name := range agentToolNamePattern.FindAllString(deprecated, -1) {
				assert.True(t, tools[name], "%s: its deprecation names %s, which %s has no tool called", tool, name, e.IntegrationID())
			}
			if !noReplacement[tool] {
				assert.NotEmpty(t, agentToolReplacements(e, tool, deprecated), "%s: its deprecation %q names no live replacement", tool, deprecated)
			}
		}
		if res.NextPageToken == "" {
			break
		}
		q.PageToken = res.NextPageToken
	}
	require.Positive(t, checked, "the catalog has deprecated agent tools to check")
}
