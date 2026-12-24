// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A card whose summary is cut at 2 KiB keeps the call's arguments whole, for
// the card to show when expanded; one whose summary shows them keeps none.
func TestConfirmationCardKeepsArgumentsTheSummaryCuts(t *testing.T) {
	f := newConfirmFixture(t)

	short := f.run(t, context.Background(), f.confirming, confirmInput)
	ir, ok := decodeInputRequired(t, short)
	require.True(t, ok)
	assert.Empty(t, ir.Arguments, "a summary that shows every argument needs no second copy")

	long := strings.Repeat("x", confirmSummaryMaxBytes+100)
	input, err := json.Marshal(map[string]any{"text": long})
	require.NoError(t, err)
	resp := f.run(t, context.Background(), f.confirming, string(input))
	ir, ok = decodeInputRequired(t, resp)
	require.True(t, ok)
	assert.Contains(t, ir.BodyMarkdown, "… (truncated)")
	var full map[string]any
	require.NoError(t, json.Unmarshal([]byte(ir.Arguments), &full), ir.Arguments)
	assert.Equal(t, long, full["text"], "the full arguments are kept")
}

func TestConfirmArgumentsAreCutPastTheirCap(t *testing.T) {
	t.Parallel()
	args := confirmArguments(map[string]any{"text": strings.Repeat("y", confirmArgumentsMaxBytes)})
	assert.LessOrEqual(t, len(args), confirmArgumentsMaxBytes+100)
	assert.Contains(t, args, "… (truncated: ")
}

// A confirmation card for a tool its vendor marks destructive says so in its
// title; any other keeps the plain title.
func TestConfirmTitleMarksADestructiveTool(t *testing.T) {
	t.Parallel()
	yes := true
	m := &reliantv1.IntegrationManifest{Id: "ads", DisplayName: "Ads", Mcp: &reliantv1.McpBackend{Snapshot: []*reliantv1.McpToolSnapshot{
		{Name: "delete_campaign", Annotations: &reliantv1.McpToolAnnotations{DestructiveHint: &yes}},
		{Name: "update_campaign"},
	}}}
	destructive := &integrationTool{manifest: m, action: &reliantv1.ActionSpec{Id: "delete_campaign", DisplayName: "Delete campaign", McpTool: "delete_campaign"}}
	plain := &integrationTool{manifest: m, action: &reliantv1.ActionSpec{Id: "update_campaign", DisplayName: "Update campaign", McpTool: "update_campaign"}}
	assert.Equal(t, "Ads: Delete campaign (destructive)", destructive.confirmTitle(nil))
	assert.Equal(t, "Ads: Update campaign", plain.confirmTitle(nil))
}
