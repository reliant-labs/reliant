// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Under a spend cap, a provider that reports no cost is refused before it is
// asked, in a turn and a compaction alike: both build their request in
// buildRequest.
func TestCostCapped_RefusesAProviderThatReportsNoCost(t *testing.T) {
	withAvailableDrivers(t, driversWith(claudeAccount("a", "alice@acme.com", 0)))
	env := newRoutingEnv(t)
	summarize := func(chatID string, live types.RuntimeContext) error {
		_, err := summarizeAfter(t, env.routing, &db.Chat{ID: chatID, UserID: "u1"}, "thread-"+chatID, turnOn(&reliantv1.ModelSelector{Id: routeModel}), live)
		return err
	}

	err := summarize("capped", types.RuntimeContext{CostCapped: true})
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr), "%v", err)
	assert.Equal(t, types.BudgetUnmeasurableErrType, appErr.Type())
	assert.Contains(t, appErr.Message(), "Claude subscription does not report what a call costs")
	assert.Contains(t, appErr.Message(), "max_minutes or max_tool_calls")

	err = summarize("uncapped", types.RuntimeContext{})
	assert.NotContains(t, errText(err), "does not report")
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestReportsCost(t *testing.T) {
	t.Parallel()
	assert.True(t, reportsCost("reliant"))
	for _, provider := range []string{"claude", "codex", "copilot", "antigravity", "anthropic", "openai", "openrouter", "gemini", "vertexai", "local"} {
		assert.False(t, reportsCost(provider), provider)
	}
}

// costDriver answers its nth request with the nth outcome.
type costDriver struct {
	pathDriver
	outcomes []costOutcome
}

type costOutcome struct {
	usd  float64
	fail bool
}

func (d *costDriver) StreamResponse(context.Context, []string, []message.Message, []tools.Tool) <-chan llm.DriverEvent {
	o := d.outcomes[d.requests]
	d.requests++
	ch := make(chan llm.DriverEvent, 1)
	defer close(ch)
	if o.fail {
		ch <- llm.DriverEvent{Type: llm.EventError, Error: errors.New("prompt is too long")}
		return ch
	}
	ch <- llm.DriverEvent{Type: llm.EventComplete, Response: &llm.DriverResponse{
		Content: "ok", FinishReason: message.FinishReasonEndTurn, Usage: llm.TokenUsage{InputTokens: 1, OutputTokens: 1, Cost: o.usd},
	}}
	return ch
}

// A compaction's requests are one cost, unknown as soon as an answered one
// reports none. A failed request leaves it known: a compaction that overflows
// must not end a run under a spend cap.
func TestUsageMeterCost(t *testing.T) {
	t.Parallel()
	var none *usageMeter
	_, answered := none.cost()
	assert.False(t, answered)

	priced, unpriced, failed := costOutcome{usd: 0.15}, costOutcome{}, costOutcome{fail: true}
	for name, tc := range map[string]struct {
		outcomes []costOutcome
		usd      float64
		answered bool
	}{
		"every request priced":     {[]costOutcome{priced, priced}, 0.3, true},
		"one answered without one": {[]costOutcome{priced, unpriced}, 0, true},
		"one failed":               {[]costOutcome{priced, failed}, 0.15, true},
		"all failed":               {[]costOutcome{failed}, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			driver := &costDriver{pathDriver: pathDriver{name: "reliant"}, outcomes: tc.outcomes}
			meter := newUsageMeter(nil, "u1", "c1", store.LLMPurposeCompaction)
			for range tc.outcomes {
				_, _ = meter.streamAndAccumulate(context.Background(), &resolvedLLMCall{Driver: driver}, nil, nil, nil)
			}
			usd, answered := meter.cost()
			assert.InDelta(t, tc.usd, usd, 1e-9)
			assert.Equal(t, tc.answered, answered)
		})
	}
}
