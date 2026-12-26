// Copyright (c) 2026 Reliant Labs
package drivererrors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSummarizeTrialRefusal(t *testing.T) {
	for _, reason := range []string{ReasonTrialModelNotIncluded, ReasonTrialParallelLimit} {
		assert.Contains(t, SummarizeTrialRefusal(`POST ".../chat/completions": 400 Bad Request {"code":"`+reason+`"}`), "Add credit to lift the limit", reason)
	}
	assert.Empty(t, SummarizeTrialRefusal("429 Too Many Requests"))
}
