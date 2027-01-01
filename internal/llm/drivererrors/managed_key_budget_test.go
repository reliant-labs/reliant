// Copyright (c) 2027 Reliant Labs
package drivererrors

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// A spent key budget reads as its sentence after any wrap, and is terminal and
// the user's, never a fault.
func TestManagedKeyBudgetSpent(t *testing.T) {
	err := fmt.Errorf("failed to stream: %w", ErrManagedKeyBudgetSpent)
	assert.Equal(t, ManagedKeyBudgetSummary, SummarizeProviderCreditExhaustion(err.Error()))
	assert.True(t, IsProviderCreditExhaustion(err))
	assert.Equal(t, svcerr.ClassUser, svcerr.Classify(err))
}
