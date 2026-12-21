// Copyright (c) 2025 Reliant Labs
package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claude56MinCLI is the first claude-cli release whose bundle names
// claude-opus-5-6 or claude-sonnet-5-6 (2.1.337 through 2.1.353 do not), taken
// as the API's floor for both models.
const claude56MinCLI = "2.1.354"

var claude56APIModels = []string{apiModelOpus56, apiModelSonnet56}

// TestClaudeCode56_ClearsCLIVersionFloor pins the 5.6 profile: it claims
// 2.1.354, derives its billing suffix rather than inventing one, and keeps the
// newest captured prompt bodies (2.1.280's).
func TestClaudeCode56_ClearsCLIVersionFloor(t *testing.T) {
	for _, apiModel := range claude56APIModels {
		t.Run(apiModel, func(t *testing.T) {
			got := claudeCodeProfileFor(apiModel)

			assert.Equal(t, "2.1.354", got.cliVersion)
			assert.True(t, cliVersionAtLeast(got.cliVersion, claude56MinCLI))
			assert.Empty(t, got.billingVersion, "no 2.1.354 billing suffix was captured; it must be derived")
			assert.Equal(t, "2.1.354."+claudeCodeFingerprint("hi", "2.1.354"), got.ccVersion("hi"))

			assert.Equal(t, profileOpus55.agent, got.agent, "prompt bodies stay the captured 2.1.280 ones")
			assert.Equal(t, profileOpus55.output, got.output, "prompt bodies stay the captured 2.1.280 ones")
			assert.True(t, got.thinkingDisplay)
			assert.Equal(t, "v2d", got.dispatchID)
			assert.Equal(t, "main", got.requestClass)
		})
	}
	// The override is the 5.6 models' alone.
	assert.Equal(t, "2.1.280", claudeCodeProfileFor(apiModelOpus55).cliVersion)
	assert.Equal(t, "2.1.321", claudeCodeProfileFor(apiModelFable52).cliVersion)
}

// Both are served at 1M with 128K output, and their requests carry
// thinking.block_binding, which the binding-controls beta admits.
func TestClaudeCode56_BetasAndMaxTokens(t *testing.T) {
	for _, apiModel := range claude56APIModels {
		t.Run(apiModel, func(t *testing.T) {
			beta := claudeCodeBetaHeader(apiModel)
			assert.Equal(t, betaOpus55, beta)
			assert.True(t, strings.Contains(beta, "context-1m-2025-08-07"))
			assert.True(t, strings.Contains(beta, thinkingBindingBeta))
			assert.Equal(t, int64(128000), claudeCodeMaxTokens(apiModel))
		})
	}
}

// The catalog's 5.6 entries reach the subscription wire as summarized display
// plus drop_block binding, the same thinking config the API-key driver sends.
func TestClaudeCode56_ThinkingConfigOnTheWire(t *testing.T) {
	for _, id := range []models.ModelID{models.Claude56Opus, models.Claude56Sonnet} {
		t.Run(string(id), func(t *testing.T) {
			model := catalogModel(t, id)
			client := NewClaudeCodeClient(llm.DriverOptions{Model: model, ReasoningEffort: "high", MaxTokens: 128000})
			params := client.preparedMessages(nil, []anthropic.MessageParam{
				anthropic.NewUserMessage(anthropic.NewTextBlock("hello")),
			}, nil)
			raw, err := json.Marshal(params)
			require.NoError(t, err)

			assert.Equal(t, map[string]any{
				"type":          "adaptive",
				"display":       "summarized",
				"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
			}, thinkingFromParams(t, raw))
			assert.Equal(t, int64(128000), params.MaxTokens)
		})
	}
}
