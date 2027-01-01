// Copyright (c) 2027 Reliant Labs
package reliant

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// LiteLLM's answer to a key that has spent its budget is known by its type,
// whatever the status, and none of its text goes on.
func TestManagedKeyBudgetSpent(t *testing.T) {
	const body = `{"error":{"message":"Budget has been exceeded! Current cost: 50.1, Max budget: 50.0","type":"budget_exceeded","param":null,"code":"422"}}`
	for _, status := range []int{422, 429, 400} {
		apierr := newOpenAIErrorForTest(t, status, body)
		retry, reason := shouldRetryReliantAPIError(apierr)
		assert.False(t, retry, status)
		assert.True(t, reliantAPIErrorIsExpected(retry, reason), status)
		f := (&ReliantClient{}).failure(1, apierr)
		assert.True(t, f.Fatal, status)
		assert.True(t, errors.Is(f.Err, drivererrors.ErrManagedKeyBudgetSpent), status)
		assert.NotContains(t, f.Err.Error(), "50", status)
	}
	other := newOpenAIErrorForTest(t, 422, `{"error":{"message":"Unprocessable","type":"invalid_request_error","code":"422"}}`)
	_, reason := shouldRetryReliantAPIError(other)
	assert.Equal(t, "non_retryable_status_422", reason)
}
