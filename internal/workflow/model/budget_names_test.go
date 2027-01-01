// Copyright (c) 2025 Reliant Labs
package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLooksLikeBudgetCap(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"max_cost_usd", "max_minutes", "max_tool_calls", "max_cost", "max_costs", "max_minute", "maxMinutes", "max-minutes", "max_tool_call", "MAX_TOOL_CALLS", "max_tolol_calls"} {
		assert.True(t, LooksLikeBudgetCap(key), key)
	}
	for _, key := range []string{"max_turns", "max_tokens", "max_writes", "max_inputs", "max", "minutes", "cost", "tools", "budget", ""} {
		assert.False(t, LooksLikeBudgetCap(key), key)
	}
}

func TestLooksLikeBudget(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"budget", "budgets", "Budget", "buget", "budgt"} {
		assert.True(t, LooksLikeBudget(key, nil), key)
	}
	assert.False(t, LooksLikeBudget("bugdet", nil))
	assert.True(t, LooksLikeBudget("bugdet", []string{"max_minutes"}))
	assert.False(t, LooksLikeBudget("widget", []string{"size"}))
	assert.False(t, LooksLikeBudget("target", []string{"max_minutes"}))
}
