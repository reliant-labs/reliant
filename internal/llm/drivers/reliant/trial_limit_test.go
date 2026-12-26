// Copyright (c) 2026 Reliant Labs
package reliant

import (
	"net/http"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// The reason survives the retries, so the chat can say what lifts the limit.
func TestRetryExhaustedKeepsTheTrialLimitsReason(t *testing.T) {
	header := http.Header{}
	header.Set(svcerr.ReasonHeader, drivererrors.ReasonTrialParallelLimit)
	for name, apierr := range map[string]*openai.Error{
		"by header": {StatusCode: 429, Response: &http.Response{Header: header}},
		"by code":   {StatusCode: 429, Code: drivererrors.ReasonTrialParallelLimit},
	} {
		assert.NotEmpty(t, drivererrors.SummarizeTrialRefusal(reliantRetryExhaustedError(apierr).Error()), name)
	}
	assert.Empty(t, drivererrors.SummarizeTrialRefusal(reliantRetryExhaustedError(&openai.Error{StatusCode: 429}).Error()))
}
