// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// transientStatuses are the answers of a provider that are tried again.
var transientStatuses = []int{404, 408, 409, 425, 429, 500, 502, 503, 504}

// streamFailure is a driver's error as CallLLM returns it.
func streamFailure(err error) error {
	return fmt.Errorf("failed to stream LLM response: LLM streaming error: %w", err)
}

// A refusal stays final whatever other numbers its text holds. Each text is a
// driver's own, and DIGITS stands where a port, a request id or a token count
// can hold the digits of a status that is retried.
func TestClassifyError_RefusalIsFinalWhateverDigitsItHolds(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"anthropic 401": `POST "http://127.0.0.1:4DIGITS9/v1/messages": 401 Unauthorized (Request-ID: req_011DIGITSCZNN) {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_011DIGITSCZNN"}`,
		"anthropic 400": `POST "http://127.0.0.1:4DIGITS9/v1/messages": 400 Bad Request (Request-ID: req_011DIGITSCZNN) {"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 12DIGITS1 > 64000, which is the maximum allowed number of output tokens for claude-sonnet-4-5"}}`,
		// OpenAI, Codex, Copilot, the local servers and Reliant's gateway: openai-go.
		"openai 401":         `POST "http://127.0.0.1:4DIGITS9/v1/responses": 401 Unauthorized {"message":"Incorrect API key provided: sk-proj-DIGITS. (request id: DIGITS)","type":"invalid_request_error","param":null,"code":"invalid_api_key"}`,
		"openai 400":         `POST "http://127.0.0.1:4DIGITS9/v1/responses": 400 Bad Request {"message":"Invalid 'max_output_tokens': integer above maximum value. Got 12DIGITS1.","type":"invalid_request_error","param":"max_output_tokens","code":"integer_above_max_value"}`,
		"openai 401 no body": `POST "http://127.0.0.1:4DIGITS9/v1/responses": 401 Unauthorized `,
		"gemini 401":         `Error 401, Message: Request had invalid authentication credentials., Status: UNAUTHENTICATED, Details: [map[requestId:DIGITS]]`,
		"gemini 400":         `Error 400, Message: Unable to submit request because it has a maxOutputTokens value of 12DIGITS1, an invalid argument., Status: INVALID_ARGUMENT, Details: []`,
		"vertex claude 401":  `API error (status 401): {"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED","request_id":"DIGITS"}}`,
		"vertex claude 400":  `API error (status 400): {"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 12DIGITS1 > 64000"},"request_id":"req_vrtx_011DIGITS"}`,
		"antigravity 401":    `antigravity: API request failed with status 401: {"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED","details":[{"requestId":"DIGITS"}]}}`,
		"antigravity 400":    `antigravity: API request failed with status 400: {"error":{"code":400,"message":"maxOutputTokens 12DIGITS1 is out of range","status":"INVALID_ARGUMENT"}}`,
		"openrouter 401":     `API request failed with status 401: {"error":{"message":"User not found.","code":401},"user_id":"user_DIGITS"}`,
		"openrouter 400":     `API request failed with status 400: {"error":{"message":"Invalid max_tokens: 12DIGITS1","code":400},"user_id":"user_DIGITS"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, status := range transientStatuses {
				err := streamFailure(errors.New(strings.ReplaceAll(text, "DIGITS", fmt.Sprint(status))))
				assert.True(t, isTerminal(classifyError(err)), "%s", err)
			}
		})
	}
}

// The control of the test above: the same forms stating a transient status are
// retried, although "invalid" in the body would end them otherwise.
func TestClassifyError_TransientStatusIsRetried(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"anthropic, openai":  `POST "https://api.test/v1/messages": STATUS NAME {"message":"invalid upstream response"}`,
		"openai-go summary":  `OpenAI API error: STATUS NAME: invalid upstream response`,
		"gemini":             `Error STATUS, Message: invalid upstream response, Status: X, Details: []`,
		"vertex claude":      `API error (status STATUS): invalid upstream response`,
		"antigravity":        `antigravity: API request failed with status STATUS: invalid upstream response`,
		"openrouter":         `API request failed with status STATUS: invalid upstream response`,
		"reliant gave up":    `maximum retry attempts reached for transient Reliant API error (status STATUS): 8 retries: invalid upstream response`,
		"sent mid-stream":    `received error while streaming: {"message":"invalid upstream response","code":STATUS}`,
		"litellm mid-stream": `received error while streaming: {"message":"invalid upstream response","code":"STATUS"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, status := range transientStatuses {
				err := streamFailure(errors.New(strings.NewReplacer("STATUS", fmt.Sprint(status), "NAME", http.StatusText(status)).Replace(text)))
				assert.False(t, isTerminal(classifyError(err)), "%s", err)
			}
		})
	}
}

// A new user's first message can reach the gateway before their key exists;
// its 404 is retried until it does.
func TestClassifyError_KeyNotProvisionedYetIsRetried(t *testing.T) {
	t.Parallel()
	err := errors.New(`POST "https://llm.reliantlabs.io/v1/responses": 404 Not Found {"message":"virtual key not found","code":"404"}`)
	assert.False(t, isTerminal(classifyError(streamFailure(err))))
	assert.False(t, isTerminal(classifyError(streamFailure(drivererrors.WithStatus(err, http.StatusNotFound)))))
}

// The status a driver recorded decides over one the text quotes.
func TestClassifyError_RecordedStatusDecides(t *testing.T) {
	t.Parallel()
	err := errors.New("gave up after status 503: invalid x-api-key")
	assert.False(t, isTerminal(classifyError(streamFailure(err))), "control: the text alone reads as 503")
	assert.True(t, isTerminal(classifyError(streamFailure(drivererrors.WithStatus(err, http.StatusUnauthorized)))))
}
