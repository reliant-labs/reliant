// Copyright (c) 2025 Reliant Labs
package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/models/message"
)

func TestResponsesAstraUserImageWire(t *testing.T) {
	requestBody := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requestBody <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"resp_1","object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(srv.Close)

	def, ok := models.MustGetRegistry().GetDefinition(string(models.GPT63Astra))
	require.True(t, ok)
	client := NewClient(llm.DriverOptions{
		Model:           def.ToModel(),
		ApiKey:          "test",
		BaseURL:         srv.URL,
		MaxTokens:       100,
		ReasoningEffort: "max",
	})
	png := []byte{0x89, 'P', 'N', 'G'}
	_, err := client.SendMessages(context.Background(), nil, []message.Message{{Role: message.User, Parts: []message.ContentPart{
		message.TextContent{Text: "What is this?"},
		message.BinaryContent{MIMEType: "image/png", Data: png},
		message.BinaryContent{MIMEType: "application/pdf", Data: []byte("pdf")},
	}}}, nil)
	require.NoError(t, err)
	body := <-requestBody
	require.Equal(t, "gpt-6.3-astra", body["model"])
	require.Equal(t, map[string]any{"effort": "max"}, body["reasoning"])
	require.NotContains(t, body, "temperature")
	require.NotContains(t, body, "prompt_cache_retention")
	input, ok := body["input"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, input)
	user, ok := input[len(input)-1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "user", user["role"])
	require.Equal(t, []any{
		map[string]any{"type": "input_text", "text": "What is this?"},
		map[string]any{"type": "input_image", "detail": "auto", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
	}, user["content"])
}

func TestResponsesUserContentShapes(t *testing.T) {
	client := &OpenaiClient{}
	for _, tt := range []struct {
		name  string
		parts []message.ContentPart
		want  any
	}{
		{"text only", []message.ContentPart{message.TextContent{Text: "one"}, message.TextContent{Text: "two"}}, "one\n\ntwo"},
		{"unsupported binary", []message.ContentPart{message.TextContent{Text: "one"}, message.BinaryContent{MIMEType: "image/svg+xml", Data: []byte("svg")}}, "one"},
		{"image only", []message.ContentPart{message.BinaryContent{MIMEType: "image/jpeg", Data: []byte("jpg")}}, []any{map[string]any{"type": "input_image", "detail": "auto", "image_url": "data:image/jpeg;base64,anBn"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wire, err := json.Marshal(client.convertMessagesToResponsesInput(nil, []message.Message{{Role: message.User, Parts: tt.parts}}))
			require.NoError(t, err)
			var input []map[string]any
			require.NoError(t, json.Unmarshal(wire, &input))
			require.Len(t, input, 1)
			require.Equal(t, tt.want, input[0]["content"])
		})
	}
}
