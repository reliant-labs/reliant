// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// A spent key budget ends the turn at once and reaches the chat as its sentence.
func TestManagedKeyBudgetSpentIsTerminalAndInWords(t *testing.T) {
	err := classifyError(fmt.Errorf("failed to stream: %w", drivererrors.ErrManagedKeyBudgetSpent))
	var app *temporal.ApplicationError
	require.True(t, errors.As(err, &app))
	assert.True(t, app.NonRetryable())
	assert.Equal(t, drivererrors.ManagedKeyBudgetSummary, extractActivityFailureSummary("call_llm", err))
}
