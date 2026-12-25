// Copyright (c) 2025 Reliant Labs
package vertexai

import (
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
)

func catalogModel(t *testing.T, id models.ModelID) models.Model {
	t.Helper()
	def, ok := models.MustGetRegistry().GetDefinition(string(id))
	if !ok {
		t.Fatalf("%s is not in the catalog", id)
	}
	return def.ToModel()
}

// Claude Opus/Sonnet 5.6, Fable 5.2 and Haiku 5.5 on Vertex carry the same thinking controls as on the
// direct API (summarized display, drop_block binding), with the binding beta in
// the body where Vertex takes betas. A 5.5 model carries neither.
func TestVertexClaude56ThinkingControlsOnTheWire(t *testing.T) {
	for _, id := range []models.ModelID{models.VertexClaude56Opus, models.VertexClaude56Sonnet, models.Claude56Opus, models.Claude52Fable, models.VertexClaude52Fable, models.VertexClaude55Haiku} {
		t.Run(string(id), func(t *testing.T) {
			c := &VertexAIClient{options: llm.DriverOptions{Model: catalogModel(t, id), ReasoningEffort: "high", MaxTokens: 64000}}
			body := captureClaudeWireBody(t, c)

			want := map[string]any{
				"type":          "adaptive",
				"display":       "summarized",
				"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
			}
			if !reflect.DeepEqual(body["thinking"], want) {
				t.Errorf("thinking = %v, want %v", body["thinking"], want)
			}
			if !reflect.DeepEqual(body["anthropic_beta"], []any{thinkingBindingBeta}) {
				t.Errorf("anthropic_beta = %v, want [%s]", body["anthropic_beta"], thinkingBindingBeta)
			}
		})
	}

	c := &VertexAIClient{options: llm.DriverOptions{Model: catalogModel(t, models.VertexClaude55Opus), ReasoningEffort: "high", MaxTokens: 64000}}
	body := captureClaudeWireBody(t, c)
	if !reflect.DeepEqual(body["thinking"], map[string]any{"type": "adaptive"}) {
		t.Errorf("5.5 thinking = %v, want bare adaptive", body["thinking"])
	}
	if _, ok := body["anthropic_beta"]; ok {
		t.Errorf("5.5 sends anthropic_beta %v, want none", body["anthropic_beta"])
	}
}

// No regional endpoint serves these models, so they go to the global host
// whatever region is configured; every other model keeps the configured one.
func TestVertexClaude56UsesTheGlobalEndpoint(t *testing.T) {
	t.Cleanup(func() { Configure("", "") })
	Configure("proj", "europe-west4")

	for _, id := range []models.ModelID{models.VertexClaude56Opus, models.VertexClaude56Sonnet, models.Claude52Fable, models.VertexClaude52Fable, models.VertexClaude55Haiku} {
		c := &VertexAIClient{options: llm.DriverOptions{Model: catalogModel(t, id)}}
		ep := c.getClaudeEndpoint(true)
		if !strings.HasPrefix(ep, "https://aiplatform.googleapis.com/v1/projects/proj/locations/global/publishers/anthropic/models/claude-") ||
			!strings.HasSuffix(ep, ":streamRawPredict") {
			t.Errorf("%s endpoint = %s, want the global host and location", id, ep)
		}
	}

	c := &VertexAIClient{options: llm.DriverOptions{Model: catalogModel(t, models.VertexClaude55Opus)}}
	if ep := c.getClaudeEndpoint(false); !strings.HasPrefix(ep, "https://europe-west4-aiplatform.googleapis.com/v1/projects/proj/locations/europe-west4/") {
		t.Errorf("5.5 endpoint = %s, want the configured region", ep)
	}

	// A deployment configured for the global location gets the global host,
	// not "global-aiplatform".
	Configure("proj", "global")
	if ep := c.getClaudeEndpoint(false); !strings.HasPrefix(ep, "https://aiplatform.googleapis.com/v1/projects/proj/locations/global/") {
		t.Errorf("global-configured endpoint = %s, want the global host", ep)
	}
}
