// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A run's outcome is judged as it ends (reliant#2753): a run that completed
// past a node whose last attempt failed handled a failure, and is not a
// success; a failed run, or one that completed into a declared failure, failed.
func TestResolveRunOutcome(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	var asked []time.Time
	var askedRuns []string
	handled := &db.HandledNodeFailure{Node: "post_failed", Error: "channel_not_found"}
	store := &MockWorkflowStatusStore{}
	storeRuns := &MockRunRecords{
		FirstHandledNodeFailureFunc: func(_ context.Context, workflowID, runID string, since time.Time) (*db.HandledNodeFailure, error) {
			asked = append(asked, since)
			askedRuns = append(askedRuns, runID)
			switch workflowID {
			case "wf-handled":
				return handled, nil
			case "wf-unreadable":
				return nil, errors.New("connection reset")
			}
			return nil, nil
		},
	}
	a := &WorkflowStatusActivity{repo: store, runs: storeRuns}
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		input WorkflowStatusInput
		want  string
	}{
		{"failed", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "failed"}, core.RunOutcomeFailed},
		{"declared failure", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "completed", Outcome: model.OutcomeFailure}, core.RunOutcomeFailed},
		{"declared skip", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "completed", Outcome: model.OutcomeSkipped}, core.RunOutcomeSkipped},
		{"a declared skip wins over a handled failure", WorkflowStatusInput{WorkflowID: "wf-handled", Status: "completed", Outcome: model.OutcomeSkipped}, core.RunOutcomeSkipped},
		{"clean completion", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "completed", RunStartedAtMs: started.UnixMilli(), RunID: "run-1"}, core.RunOutcomeSucceeded},
		{"completed past a failed node", WorkflowStatusInput{WorkflowID: "wf-handled", Status: "completed", RunStartedAtMs: started.UnixMilli()}, core.RunOutcomeFailureHandled},
		{"unreadable attempts keep the old reading", WorkflowStatusInput{WorkflowID: "wf-unreadable", Status: "completed"}, core.RunOutcomeSucceeded},
		{"cancelled has none", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "cancelled"}, ""},
		{"started has none", WorkflowStatusInput{WorkflowID: "wf-clean", Status: "started"}, ""},
	} {
		got := a.resolveRunOutcome(ctx, tc.input)
		assert.Equal(t, tc.want, got.outcome, tc.name)
		if tc.want == core.RunOutcomeFailureHandled {
			assert.Same(t, handled, got.handled, tc.name)
		} else {
			assert.Nil(t, got.handled, tc.name)
		}
	}

	// Only a completion reads the attempts: the run's own, by its id, and
	// for a run with no id, from the run's start (less the clock skew
	// allowance); with no start, every attempt.
	require.Len(t, asked, 3)
	assert.Equal(t, []string{"run-1", "", ""}, askedRuns, "the run's id is what its attempts are read by")
	assert.True(t, started.Add(-runStartSkew).Equal(asked[0]), "since is the start less the skew allowance: %v", asked[0])
	assert.True(t, asked[2].IsZero())

	assert.Equal(t, `the run completed, but node "post_failed" failed and its failure path ran: channel_not_found`, handledFailureDetail(handled))
	assert.Empty(t, handledFailureDetail(nil))
}

// The outcome read runs on a budget of its own, inside the attempt's: an
// unbounded read that ran out the attempt's deadline failed the status write
// behind it ("transaction begin failed: context deadline exceeded", prod
// 2026-11-29). A read past its budget is judged as any failed read, and the
// attempt's context is left for the write.
func TestResolveRunOutcome_ReadHasItsOwnBudget(t *testing.T) {
	t.Parallel()

	attemptCtx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	var readDeadline time.Time
	a := &WorkflowStatusActivity{repo: &MockWorkflowStatusStore{}, runs: &MockRunRecords{
		FirstHandledNodeFailureFunc: func(ctx context.Context, _, _ string, _ time.Time) (*db.HandledNodeFailure, error) {
			readDeadline, _ = ctx.Deadline()
			return nil, context.DeadlineExceeded
		},
	}}
	before := time.Now()
	got := a.resolveRunOutcome(attemptCtx, WorkflowStatusInput{WorkflowID: "wf", Status: "completed", RunID: "run-1"})

	assert.Equal(t, core.RunOutcomeSucceeded, got.outcome, "a read past its budget keeps the old reading")
	require.False(t, readDeadline.IsZero(), "the read must carry a deadline")
	assert.False(t, readDeadline.After(before.Add(runOutcomeReadBudget).Add(time.Second)),
		"the read's deadline is its own budget, not the attempt's: %v", readDeadline.Sub(before))
	assert.NoError(t, attemptCtx.Err(), "the attempt's context is left for the status write")
}

// The outcome lands on the run row in the terminal status's transaction, and
// on the launch event beside its run_status, with the handled node as the
// firing's detail.
func TestWorkflowStatus_RecordsTheRunOutcome(t *testing.T) {
	t.Parallel()

	var rowOutcome, eventOutcome, eventDetail string
	store := &MockWorkflowStatusStore{}
	storeRuns := &MockRunRecords{
		FirstHandledNodeFailureFunc: func(context.Context, string, string, time.Time) (*db.HandledNodeFailure, error) {
			return &db.HandledNodeFailure{Node: "post_failed", Error: "channel_not_found"}, nil
		},
		SetWorkflowRunOutcomeFunc: func(_ context.Context, _ string, outcome string) error {
			rowOutcome = outcome
			return nil
		},
		SetLaunchEventRunOutcomeFunc: func(_ context.Context, _ string, outcome string) error {
			eventOutcome = outcome
			return nil
		},
		SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _ string, detail string) error {
			eventDetail = detail
			return nil
		},
		SetLaunchEventRunStatusFunc: func(context.Context, string, string) error { return nil },
	}
	a := &WorkflowStatusActivity{repo: store, runs: storeRuns}
	input := WorkflowStatusInput{WorkflowID: "wf", ChatID: "chat", Status: "completed", LaunchRun: true}
	input.resolved = a.resolveRunOutcome(context.Background(), input)

	require.NoError(t, a.setRunOutcome(context.Background(), input))
	a.recordLaunchRunStatus(context.Background(), input)

	assert.Equal(t, core.RunOutcomeFailureHandled, rowOutcome)
	assert.Equal(t, core.RunOutcomeFailureHandled, eventOutcome)
	assert.Contains(t, eventDetail, "post_failed")
}

// The owner's clients are told to read their Inbox only when the run's end can
// move its automation there, and after everything the Inbox reads is written.
func TestWorkflowStatus_TellsTheInboxWhenTheAutomationsHealthMoves(t *testing.T) {
	t.Parallel()
	for _, moves := range []bool{true, false} {
		var recorded []string
		runs := &MockRunRecords{
			SetLaunchEventRunStatusFunc: func(context.Context, string, string) error {
				recorded = append(recorded, "status")
				return nil
			},
			SetLaunchEventRunOutcomeFunc: func(context.Context, string, string) error {
				recorded = append(recorded, "outcome")
				return nil
			},
			LaunchRunMovesInboxFunc: func(_ context.Context, chatID string) (string, bool, error) {
				assert.Equal(t, "chat", chatID)
				assert.Equal(t, []string{"status", "outcome"}, recorded, "read before the result was recorded")
				return "owner", moves, nil
			},
		}
		inbox := &MockUserRefetcher{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }}
		a := &WorkflowStatusActivity{repo: &MockWorkflowStatusStore{}, runs: runs, inbox: inbox}
		input := WorkflowStatusInput{WorkflowID: "wf", ChatID: "chat", Status: "completed", LaunchRun: true}
		input.resolved.outcome = core.RunOutcomeSucceeded

		a.recordLaunchRunStatus(context.Background(), input)

		calls := inbox.Calls("EmitUserRefetch")
		if !moves {
			assert.Empty(t, calls)
			continue
		}
		require.Len(t, calls, 1)
		assert.Equal(t, "owner", calls[0].Args[1])
		assert.Equal(t, core.RefetchInbox, calls[0].Args[2])
	}
}
