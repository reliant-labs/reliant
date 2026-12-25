// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// runPhoneTitle runs the workflow against looks, the activity's answers, and
// returns the inputs it was given and how long the workflow took.
func runPhoneTitle(t *testing.T, look func(n int) (handlers.TitlePhoneChatOutput, error)) ([]handlers.TitlePhoneChatInput, time.Duration) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var inputs []handlers.TitlePhoneChatInput
	env.RegisterActivityWithOptions(func(_ context.Context, in handlers.TitlePhoneChatInput) (handlers.TitlePhoneChatOutput, error) {
		inputs = append(inputs, in)
		return look(len(inputs))
	}, activity.RegisterOptions{Name: handlers.TitlePhoneChatActivityName})
	started := env.Now()
	env.ExecuteWorkflow(TitlePhoneChatWorkflow, core.PhoneChatTitleJob{ChatID: "chat-1", Placeholder: "Voice call · Dec 23"})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return inputs, env.Now().Sub(started)
}

func TestTitlePhoneChatWorkflow_StopsOnceNamed(t *testing.T) {
	inputs, _ := runPhoneTitle(t, func(n int) (handlers.TitlePhoneChatOutput, error) {
		return handlers.TitlePhoneChatOutput{Done: n == 3}, nil
	})
	require.Len(t, inputs, 3)
	for _, in := range inputs {
		assert.Equal(t, handlers.TitlePhoneChatInput{ChatID: "chat-1", Placeholder: "Voice call · Dec 23"}, in)
	}
}

// Nobody says a call is over: the last look, three minutes on, takes what there is.
func TestTitlePhoneChatWorkflow_LastLookTakesWhatThereIs(t *testing.T) {
	inputs, took := runPhoneTitle(t, func(int) (handlers.TitlePhoneChatOutput, error) {
		return handlers.TitlePhoneChatOutput{}, nil
	})
	require.Len(t, inputs, len(phoneTitleWaits))
	for i, in := range inputs {
		assert.Equal(t, i == len(inputs)-1, in.Last, "look %d", i)
	}
	assert.InDelta(t, 3*time.Minute, took, float64(5*time.Second))
}

// A look that fails is followed by the next one, never by itself again, so a run
// asks the model once a look at most.
func TestTitlePhoneChatWorkflow_AFailedLookIsNotRepeated(t *testing.T) {
	inputs, _ := runPhoneTitle(t, func(n int) (handlers.TitlePhoneChatOutput, error) {
		if n == 1 {
			return handlers.TitlePhoneChatOutput{}, errors.New("provider blip")
		}
		return handlers.TitlePhoneChatOutput{Done: true}, nil
	})
	assert.Len(t, inputs, 2)
	inputs, _ = runPhoneTitle(t, func(int) (handlers.TitlePhoneChatOutput, error) {
		return handlers.TitlePhoneChatOutput{}, errors.New("provider down")
	})
	assert.Len(t, inputs, len(phoneTitleWaits))
}
