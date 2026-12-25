// Copyright (c) 2025 Reliant Labs
package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// catalogModel is the catalog's own projection of id, so these tests follow
// models.yaml rather than restating its driver_settings.
func catalogModel(t *testing.T, id models.ModelID) models.Model {
	t.Helper()
	def, ok := models.MustGetRegistry().GetDefinition(string(id))
	require.True(t, ok, "%s is in the catalog", id)
	return def.ToModel()
}

func thinkingFromParams(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body struct {
		Thinking map[string]any `json:"thinking"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	return body.Thinking
}

// Opus/Sonnet 5.6, Fable 5.2 and Haiku 5.5 return empty thinking blocks unless asked for summaries, and
// move longer text between tool calls into them; and they refuse a replayed
// block whose prefix changed unless told to drop it. Both requests carry the
// catalog's answer to each.
func TestAnthropicClient_Claude56ThinkingControls(t *testing.T) {
	for _, id := range []models.ModelID{models.Claude56Opus, models.Claude56Sonnet, models.Claude52Fable, models.Claude55Haiku} {
		t.Run(string(id), func(t *testing.T) {
			client := NewAnthropicClient(llm.DriverOptions{Model: catalogModel(t, id), MaxTokens: 4096})
			raw, err := client.preparedMessages(nil, nil, nil).MarshalJSON()
			require.NoError(t, err)

			assert.Equal(t, map[string]any{
				"type":          "adaptive",
				"display":       "summarized",
				"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
			}, thinkingFromParams(t, raw))
		})
	}
}

// A model without the settings keeps its bare adaptive config: display and
// block_binding are per-model API facts, not driver defaults.
func TestAnthropicClient_Claude55ThinkingUnchanged(t *testing.T) {
	client := NewAnthropicClient(llm.DriverOptions{Model: catalogModel(t, models.Claude55Opus), MaxTokens: 4096})
	raw, err := client.preparedMessages(nil, nil, nil).MarshalJSON()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"type": "adaptive"}, thinkingFromParams(t, raw))
}

// block_binding is admitted only behind its beta, so the request that carries
// it carries the header too, and one that does not, does not.
func TestAnthropicClient_ThinkingBindingBetaHeader(t *testing.T) {
	cases := []struct {
		id       models.ModelID
		wantBeta bool
	}{
		{models.Claude56Opus, true},
		{models.Claude56Sonnet, true},
		{models.Claude52Fable, true},
		{models.Claude55Haiku, true},
		{models.Claude55Opus, false},
	}
	for _, tc := range cases {
		t.Run(string(tc.id), func(t *testing.T) {
			var betas []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				betas = r.Header.Values("anthropic-beta")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			defer srv.Close()

			client := NewAnthropicClient(llm.DriverOptions{
				Model:     catalogModel(t, tc.id),
				MaxTokens: 4096,
				ApiKey:    "k",
				BaseURL:   srv.URL,
			})
			_, err := client.newMessage(context.Background(), client.preparedMessages(nil, nil, nil))
			require.NoError(t, err)

			if tc.wantBeta {
				assert.Contains(t, betas, thinkingBindingBeta)
			} else {
				assert.NotContains(t, betas, thinkingBindingBeta)
			}
		})
	}
}

// The backstop for a request that did not ask the API to drop mismatched
// blocks: the "bound to a different conversation" 400 is recovered the way an
// unverifiable signature is, once, without thinking blocks.
func TestStreamRetriesOnceWithoutThinkingBlocksOnBindingMismatch(t *testing.T) {
	const boundBody = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: thinking block is bound to a different conversation"}}`
	rec := &bodyRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if len(rec.bodies) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(boundBody))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(okSSE))
	}))
	defer srv.Close()

	events := collect(t, testBaseClient(srv.URL).streamResponseInternal(context.Background(), thinkingParams()))

	require.Len(t, rec.bodies, 2)
	assert.NotContains(t, rec.bodies[1], `"type":"thinking"`)
	assert.Equal(t, llm.EventComplete, events[len(events)-1].Type)
	for _, ev := range events {
		assert.NotEqual(t, llm.EventError, ev.Type)
	}
}

func outputConfigFromParams(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body struct {
		OutputConfig map[string]any `json:"output_config"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	return body.OutputConfig
}

// The API-key driver sends the effort the tier or caller chose. Without it an
// adaptive model runs at the API's default — medium on Sonnet 5.6, where Sonnet
// 5.5 defaulted to high — so [moderate] would silently drop an effort level.
func TestAnthropicClient_SendsEffortOnAdaptiveModels(t *testing.T) {
	for _, effort := range []string{"low", "medium", "high", "xhigh"} {
		client := NewAnthropicClient(llm.DriverOptions{
			Model:           catalogModel(t, models.Claude56Sonnet),
			ReasoningEffort: effort,
			MaxTokens:       4096,
		})
		raw, err := client.preparedMessages(nil, nil, nil).MarshalJSON()
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"effort": effort}, outputConfigFromParams(t, raw), effort)
	}

	// A budget-tier model takes no output_config at all.
	budget := NewAnthropicClient(llm.DriverOptions{
		Model:           models.Model{APIModel: "claude-haiku-4-5-20251001", CanReason: true, ThinkingMode: "budget"},
		ReasoningEffort: "high",
		MaxTokens:       4096,
	})
	raw, err := budget.preparedMessages(nil, nil, nil).MarshalJSON()
	require.NoError(t, err)
	assert.Nil(t, outputConfigFromParams(t, raw))
}

// Clients built for other hosts (GitHub Copilot) inject their own
// output_config, so the shared constructor leaves it out.
func TestAnthropicClientWithOptions_LeavesEffortToTheCaller(t *testing.T) {
	client := NewAnthropicClientWithOptions(llm.DriverOptions{
		Model:           catalogModel(t, models.Claude56Sonnet),
		ReasoningEffort: "high",
		MaxTokens:       4096,
	})
	raw, err := client.preparedMessages(nil, nil, nil).MarshalJSON()
	require.NoError(t, err)
	assert.Nil(t, outputConfigFromParams(t, raw))
}
