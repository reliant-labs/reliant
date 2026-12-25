// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Reliant ends a model call that shows no output in time. The chat called that
// "Request to the AI provider timed out", although the limit is Reliant's own
// and the model was often still thinking. The error's text is spelled out here
// because it is what stored errors and log queries hold.
func TestFirstTokenTimeoutIsNotBlamedOnTheProvider(t *testing.T) {
	t.Parallel()
	const (
		raw = "failed to stream LLM response: llm stream first-token timeout: no output token before the first-token deadline"
		// The retry-exhaustion row: Temporal's ActivityError frame around it.
		atWorkflow = "activity error (type: CallLLM, scheduledEventID: 5, startedEventID: 6, identity: w): " +
			raw + " (type: wrapError, retryable: true)"
		want = "Reliant stopped this model call because no output appeared for several minutes. " +
			"If this keeps happening, choose a lower thinking level or another model"
	)

	assert.Equal(t, want, extractActivityErrorSummary("CallLLM", raw), "the row that is retrying")
	assert.Equal(t, want, extractLLMErrorSummary(atWorkflow), "the row that paused the chat")
	assert.Equal(t, want, oneLineError(errors.New(atWorkflow)), "a sub-agent's report to its parent")
	assert.Equal(t, "Step 'call_llm' failed: "+want+". Workflow paused — send a message to retry.",
		humanizeRetryError("call_llm", errors.New(atWorkflow)), "the paused row's detail")

	// Only the words change. The new text must not turn the failure into one
	// that waits for provider capacity, in either place it is read.
	assert.False(t, providerCapacityError(errors.New(atWorkflow)))
	assert.False(t, providerCapacityError(errors.New(want)))
}

// The provider's own timeouts, and the transport's other limits, keep the
// summary they had.
func TestOtherLLMTimeoutsKeepTheirSummary(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"context deadline exceeded: timeout waiting for LLM response",
		"llm stream idle timeout: provider sent no data before the idle deadline",
		"litellm: 408 request timeout",
	} {
		assert.Equal(t, providerTimeoutSummary, extractActivityErrorSummary("CallLLM", raw))
	}
}
