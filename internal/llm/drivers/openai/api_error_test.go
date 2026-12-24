// Copyright (c) 2025 Reliant Labs
package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	openaisdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

const promptTooLongBody = `{"error":{"message":"prompt is too long: 210000 tokens > 200000 maximum","type":"invalid_request_error","code":null}}`

// sdkAPIError is the error openai-go returns for a provider's 400, from a
// real round trip.
func sdkAPIError(t *testing.T, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	client := llm.NewOpenAISDKClient(option.WithBaseURL(srv.URL), option.WithAPIKey("k"), option.WithMaxRetries(0))
	_, err := client.Chat.Completions.New(context.Background(), openaisdk.ChatCompletionNewParams{Model: "gpt-5"})
	require.Error(t, err)
	return err
}

// openai-go prints only "OpenAI API error: 400 Bad Request" for an API error.
// The provider's words must survive into the text everything downstream reads:
// the message the user sees, context-overflow classification, and the status
// parsed back from text after Temporal stringifies the error.
func TestWithAPIErrorDetail_KeepsTheProviderMessage(t *testing.T) {
	t.Parallel()
	raw := sdkAPIError(t, promptTooLongBody)

	err := WithAPIErrorDetail(raw)
	text := err.Error()
	assert.Contains(t, text, "prompt is too long: 210000 tokens > 200000 maximum")
	assert.Contains(t, text, `/chat/completions": 400 Bad Request {`)
	assert.Regexp(t, `^POST "http://127\.0\.0\.1:\d+/chat/completions": 400 Bad Request \{"message"`, text,
		"the text openai-go printed before v3.71")
	assert.Equal(t, http.StatusBadRequest, drivererrors.StatusFromText(text))
	assert.True(t, drivererrors.IsContextOverflow(errors.New(text)), "classified from text alone, as after Temporal")

	var apiErr *openaisdk.Error
	require.ErrorAs(t, err, &apiErr, "the SDK error stays in the chain")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.ErrorIs(t, err, raw)

	assert.Same(t, err, WithAPIErrorDetail(err), "applying it twice changes nothing")
}

func TestWithAPIErrorDetail_KeepsAWrappersText(t *testing.T) {
	t.Parallel()
	raw := sdkAPIError(t, promptTooLongBody)
	wrapped := fmt.Errorf("streaming failed: %w", raw)

	text := WithAPIErrorDetail(wrapped).Error()
	assert.Regexp(t, `^streaming failed: POST ".*": 400 Bad Request \{"message":"prompt is too long`, text)
}

func TestWithAPIErrorDetail_PassesOtherErrorsThrough(t *testing.T) {
	t.Parallel()
	assert.NoError(t, WithAPIErrorDetail(nil))
	plain := errors.New("dial tcp: connection refused")
	assert.Same(t, plain, WithAPIErrorDetail(plain))
}

// The driver path end to end: a 400 on the Responses stream reaches the
// consumer with the provider's message, and is not retried.
func TestResponsesStream_A400KeepsTheProviderMessage(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(promptTooLongBody))
	}))
	defer srv.Close()

	events := drainOpenAI(t, responsesTestClient(srv.URL))
	last := events[len(events)-1]
	require.Equal(t, llm.EventError, last.Type)
	assert.Contains(t, last.Error.Error(), "prompt is too long")
	assert.Equal(t, http.StatusBadRequest, drivererrors.StatusFromText(last.Error.Error()))
	var apiErr *openaisdk.Error
	assert.ErrorAs(t, last.Error, &apiErr)
	assert.EqualValues(t, 1, hits.Load())
}
