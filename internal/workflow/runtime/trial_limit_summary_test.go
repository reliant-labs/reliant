// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// The gateway's trial refusals reach the chat as plain words, ahead of the
// rate-limit and JSON patterns that would otherwise answer for them.
func TestActivityErrorSummary_FreeTrialRefusals(t *testing.T) {
	for _, msg := range []string{
		`POST "https://gateway/v1/chat/completions": 400 Bad Request {"code":"` + drivererrors.ReasonTrialModelNotIncluded + `","message":"not included"}`,
		"maximum retry attempts reached for rate limit: 8 retries (" + drivererrors.ReasonTrialParallelLimit + ")",
	} {
		assert.Equal(t, drivererrors.SummarizeTrialRefusal(msg), extractActivityErrorSummary("call_llm", msg), msg)
		assert.NotEmpty(t, drivererrors.SummarizeTrialRefusal(msg), msg)
	}
}
