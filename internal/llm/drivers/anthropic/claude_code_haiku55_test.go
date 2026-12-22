// Copyright (c) 2025 Reliant Labs
package anthropic

import (
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeCodeHaiku55(t *testing.T) {
	resolved, err := models.MustGetRegistry().Resolve(models.ModelSelector{ID: string(models.Claude55Haiku)}, []string{"claude"})
	require.NoError(t, err)
	require.Equal(t, "claude", resolved.Provider.Driver)
	require.Equal(t, apiModelHaiku55, resolved.Provider.APIModel)

	assert.Equal(t, profileFable52, claudeCodeProfileFor(apiModelHaiku55))
	assert.Contains(t, claudeCodeBetaHeader(apiModelHaiku55), thinkingBindingBeta)

	model := resolved.Definition.ToModel()
	model.APIModel = resolved.Provider.APIModel
	client := NewClaudeCodeClient(llm.DriverOptions{Model: model, ReasoningEffort: "high", MaxTokens: 128000})
	params := client.preparedMessages(nil, []anthropic.MessageParam{
		anthropic.NewUserMessage(anthropic.NewTextBlock("hello")),
	}, nil)
	raw, err := params.MarshalJSON()
	require.NoError(t, err)

	assert.Equal(t, anthropic.Model(apiModelHaiku55), params.Model)
	assert.Equal(t, int64(128000), params.MaxTokens)
	assert.Equal(t, map[string]any{
		"type":          "adaptive",
		"display":       "summarized",
		"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
	}, thinkingFromParams(t, raw))
	assert.Equal(t, map[string]any{"effort": "high"}, outputConfigFromParams(t, raw))
	assert.NotContains(t, string(raw), `"temperature"`)
	assert.NotContains(t, string(raw), `"fallbacks"`)
}
