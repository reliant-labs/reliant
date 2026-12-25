// Copyright (c) 2025 Reliant Labs
package anthropic

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var claude56APIModels = []string{apiModelOpus56, apiModelSonnet56}

func TestClaudeCode56_CapturedProfile(t *testing.T) {
	for _, apiModel := range claude56APIModels {
		t.Run(apiModel, func(t *testing.T) {
			got := claudeCodeProfileFor(apiModel)

			assert.Equal(t, "2.1.355", got.cliVersion)
			assert.Equal(t, "0.128.0", got.stainlessVersion)
			assert.Equal(t, "v26.12.1", got.stainlessRuntime)
			assert.Empty(t, got.billingVersion, "billing suffix must be derived per conversation")
			assert.Equal(t, "2.1.355."+claudeCodeFingerprint("hi", "2.1.355"), got.ccVersion("hi"))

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
			betas := strings.Split(beta, ",")
			assert.NotContains(t, betas, "context-1m-2025-08-07")
			assert.Contains(t, betas, thinkingBindingBeta)
			assert.Contains(t, betas, "thinking-display-updates-2026-08-18")
			assert.Contains(t, betas, "inline-tools-2026-09-15")
			assert.Contains(t, betas, "fallback-credit-2026-06-01")
			assert.Contains(t, betas, "message-threads-2026-08-12")
			assert.Equal(t, int64(128000), claudeCodeMaxTokens(apiModel))
		})
	}
}

func TestClaudeCode56_HeadersOnTheWire(t *testing.T) {
	srv := newVersionFloorServer(t)
	for _, id := range []models.ModelID{models.Claude56Opus, models.Claude56Sonnet} {
		t.Run(string(id), func(t *testing.T) {
			model := catalogModel(t, id)
			client := NewClaudeCodeClient(llm.DriverOptions{
				Model: model, BaseURL: srv.url(), ApiKey: "sk-ant-oat01-test", MaxTokens: 4096,
			})
			_, err := client.SendMessages(context.Background(), nil, []message.Message{{
				ID: "u-1", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hello"}},
			}}, nil)
			require.NoError(t, err)
			req := srv.last()
			assert.Equal(t, "claude-cli/2.1.355 (external, cli)", req.header.Get("User-Agent"))
			assert.Equal(t, "2023-06-01", req.header.Get("Anthropic-Version"))
			assert.Equal(t, "v2d", req.header.Get("Anthropic-Dispatch-Id"))
			assert.Equal(t, "main", req.header.Get("X-Claude-Code-Request-Class"))
			assert.Equal(t, "0.128.0", req.header.Get("X-Stainless-Package-Version"))
			assert.Equal(t, "v26.12.1", req.header.Get("X-Stainless-Runtime-Version"))
			assert.Equal(t, beta56, req.header.Get("Anthropic-Beta"))
			assert.Contains(t, string(req.body), `"model":"`+model.APIModel+`"`)
			assert.Regexp(t, `cc_version=2\.1\.355\.[a-f0-9]{3};`, string(req.body))
		})
	}
}

// The subscription driver uses updates display while preserving drop_block
// binding for replay across tool changes and compaction.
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
				"display":       "updates",
				"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
			}, thinkingFromParams(t, raw))
			assert.Equal(t, int64(128000), params.MaxTokens)
		})
	}
}
