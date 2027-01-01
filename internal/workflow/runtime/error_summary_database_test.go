// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A 401 nobody could judge because the database was away fails the step as a database outage. When
// the last attempt is used up the run pauses, and what the person reads then must not send them to
// sign in again: the sign-in may be fine. The transports' words are spelled out as they arrive
// here; internal/workersetup's outage tests pin that they do.
func TestDatabaseOutageTextNamesNoSignIn(t *testing.T) {
	t.Parallel()
	const refused = "failed to connect to `user=u database=db`: 127.0.0.1:5432 (127.0.0.1): dial error: dial tcp 127.0.0.1:5432: connect: connection refused"
	hung := fmt.Errorf("claude token refresh postponed: account store temporarily unavailable: %w: timeout: %w", dbconn.ErrNoAnswer, context.DeadlineExceeded)
	closed := fmt.Errorf("claude token refresh postponed: account store temporarily unavailable: %w", dbconn.MarkNoAnswer(pgconn.ErrConnClosed))
	for name, cause := range map[string]error{
		"claude, refused":      fmt.Errorf(`LLM streaming error: Post "https://api.anthropic.com/v1/messages?beta=true": the account's current token could not be read: %s`, refused),
		"codex, refused":       fmt.Errorf(`LLM streaming error: Post "https://chatgpt.com/backend-api/codex/responses": the account's current token could not be read: %s`, refused),
		"antigravity, refused": fmt.Errorf(`LLM streaming error: antigravity: request failed: Post "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": the account's current token could not be read: %s`, refused),
		"claude, hung":         fmt.Errorf(`LLM streaming error: Post "https://api.anthropic.com/v1/messages?beta=true": the account's current token could not be read: %w`, hung),
		"claude, closed":       fmt.Errorf(`LLM streaming error: Post "https://api.anthropic.com/v1/messages?beta=true": the account's current token could not be read: %w`, closed),
		"codex, hung":          fmt.Errorf(`LLM streaming error: Post "https://chatgpt.com/backend-api/codex/responses": the account's current token could not be read: %w`, hung),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWrapperHarness(t, "CallLLM", func(context.Context, types.ActivityInput) (*reliantv1.CallLLMOutput, error) {
				return nil, cause
			}, withOutageClock(newVirtualClock()))
			_, err := h.run(t, "CallLLM", callLLMInput(nil))
			require.Error(t, err)

			const paused = "The database is briefly unavailable. Workflow paused — send a message to retry."
			assert.Equal(t, paused, pausedSummary(extractLLMErrorSummary(err.Error())), "the row that paused the chat")
			assert.Equal(t, "Step 'call_llm' failed: "+paused, humanizeRetryError("call_llm", err), "its detail")
			// A step inside a loop shows the error itself as the detail, and the chat offers the
			// provider settings when that text asks for a sign-in.
			for _, word := range []string{"401", "unauthorized", "reconnect", "sign in", "log in", "session expired", "authentication"} {
				assert.NotContains(t, strings.ToLower(err.Error()), word)
			}
		})
	}
}

// Every summary that promises a retry drops the promise once the run has paused.
func TestPausedSummaryPromisesNoRetry(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"save message: driver: bad connection":    "Lost the database connection. Workflow paused — send a message to retry.",
		"save message: could not serialize":       "Busy saving several things at once. Workflow paused — send a message to retry.",
		"stream llm response: 529 overloaded":     "The AI provider is currently overloaded. Workflow paused — send a message to retry.",
		"canceling statement due to lock timeout": "The database took too long to answer, so this step timed out. Workflow paused — send a message to retry.",
	} {
		assert.Equal(t, want, pausedSummary(extractLLMErrorSummary(errors.New(raw).Error())))
	}
}
