// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// Closing a card is tried without end, so from the tenth failure on each one
// names the card in the log.
func TestACardThatCannotBeClosedIsReported(t *testing.T) {
	away := errors.New("the database is away")
	question := NewQuestionResolveActivity(&MockQuestionResolveStore{GetQuestionByIDFunc: func(context.Context, string) (*db.Question, error) {
		return nil, away
	}}, &MockQuestionWriter{})
	approval := NewApprovalResolveActivity(&MockApprovalCloser{ResolvePendingApprovalFunc: func(context.Context, string, int32, string, string) (bool, error) {
		return false, away
	}})
	for name, input := range map[string]interface{}{
		"QuestionResolve": QuestionResolveInput{QuestionID: "card-7"},
		"ApprovalResolve": ApprovalResolveInput{ApprovalID: "card-7", Status: "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(question.Execute, activity.RegisterOptions{Name: "QuestionResolve"})
			env.RegisterActivityWithOptions(approval.Execute, activity.RegisterOptions{Name: "ApprovalResolve"})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 12}})
				return workflow.ExecuteActivity(ctx, name, input).Get(ctx, nil)
			})
			require.Error(t, env.GetWorkflowError())

			var warned []string
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "still cannot be closed") {
					warned = append(warned, line)
				}
			}
			require.Len(t, warned, 3, "attempts 10, 11 and 12")
			assert.Contains(t, warned[0], `"cardID":"card-7"`)
			assert.Contains(t, warned[0], away.Error())
		})
	}
}

// Whatever the failure says, closing a card is tried again.
func TestCardCloseErrorIsRetried(t *testing.T) {
	t.Parallel()
	_, retry := (&cardCloseError{assert.AnError}).RetryAfter()
	assert.True(t, retry)
	assert.ErrorIs(t, &cardCloseError{assert.AnError}, assert.AnError)
}
