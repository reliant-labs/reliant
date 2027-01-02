// Copyright (c) 2026 Reliant Labs
package drivererrors

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStatusFromText(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		text string
		want int
	}{
		"openai request line":             {openaiChatOverflow, 400},
		"anthropic request line":          {anthropicRateLimit, 429},
		"a status Go has no name for":     {anthropicOverloaded, 529},
		"openrouter":                      {openrouterOverflow, 400},
		"copilot":                         {copilotOverflow, 400},
		"gemini":                          {geminiExhausted, 429},
		"status and name alone":           {lmStudioOverflow, 400},
		"status and name in lower case":   {"stream llm response: 503 service unavailable", 503},
		"openai-go's own summary":         {"OpenAI API error: 429 Too Many Requests", 429},
		"the body quotes another status":  {`POST "https://api.test/v1": 401 Unauthorized {"message":"upstream said 429 Too Many Requests, status 503"}`, 401},
		"a token count":                   {"prompt is too long: 204291 tokens > 200000 maximum", 0},
		"a count of exactly three digits": {"429 tokens over the limit", 0},
		"a port":                          {`Post "http://127.0.0.1:42979/v1/messages": EOF`, 0},
		"a request id":                    {"(Request-ID: req_011CZ429) overloaded", 0},
		"a code sent mid-stream":          {`received error while streaming: {"code":429,"message":"slow down"}`, 0},
		"empty":                           {"", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, StatusFromText(tt.text), tt.text)
		})
	}
}

func TestStatusOf(t *testing.T) {
	t.Parallel()
	refused := errors.New(`POST "http://127.0.0.1:42979/v1": 401 Unauthorized {"message":"no"}`)
	for name, tt := range map[string]struct {
		err  error
		want int
	}{
		"nil":                      {nil, 0},
		"read from the text":       {refused, 401},
		"recorded beats the text":  {fmt.Errorf("gave up after status 429: %w", WithStatus(refused, 401)), 401},
		"no status anywhere":       {errors.New("connection reset by peer"), 0},
		"openrouter mid-stream":    {errors.New(`received error while streaming: {"code":502,"message":"Provider returned error"}`), 502},
		"litellm mid-stream":       {errors.New(`received error while streaming: {"message":"slow down","type":null,"param":null,"code":"429"}`), 429},
		"a word for a code":        {errors.New(`received error while streaming: {"code":"invalid_prompt"}`), 0},
		"anthropic mid-stream":     {WithStatus(errors.New(`POST "https://api.anthropic.com/v1/messages": 200 OK {"type":"error","error":{"type":"overloaded_error"}}`), 200), 200},
		"a code against a refusal": {WithStatus(errors.New(`POST "https://api.test/v1": 400 Bad Request {"code":429}`), 400), 400},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, StatusOf(tt.err))
		})
	}
}

func TestWithStatus_KeepsTheError(t *testing.T) {
	t.Parallel()
	cause := errors.New(anthropicRateLimit)
	marked := WithStatus(cause, 429)
	assert.ErrorIs(t, marked, cause)
	assert.Equal(t, cause.Error(), marked.Error())
	assert.Same(t, marked, WithStatus(marked, 500), "the first status stands")
	assert.Same(t, cause, WithStatus(cause, 0), "an unknown status is not recorded")
	assert.NoError(t, WithStatus(nil, 429))
}
