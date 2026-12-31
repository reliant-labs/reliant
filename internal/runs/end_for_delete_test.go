// Copyright (c) 2025 Reliant Labs
package runs

import (
	"context"
	"errors"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The run ends itself: it is cancelled, never terminated, and EndForDelete
// returns once its execution has closed.
func TestEndForDelete_CancelsTheRunAndWaitsUntilItHasClosed(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter, temporal.closeOnQuery = 2, 2

	wasOpen, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.NoError(t, err)
	assert.True(t, wasOpen)
	assert.Equal(t, []string{"wf-1"}, temporal.cancelled)
	assert.Empty(t, temporal.terminated)
}

func TestEndForDelete_ARunThatHasEndedNeedsNothing(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_TIMED_OUT

	wasOpen, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.NoError(t, err)
	assert.False(t, wasOpen)
	assert.Empty(t, temporal.cancelled)
	assert.Empty(t, temporal.terminated)
}

func TestEndForDelete_ARunTemporalDoesNotHaveNeedsNothing(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.notFound = true

	wasOpen, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.NoError(t, err)
	assert.False(t, wasOpen)
}

func TestEndForDelete_ATemporalThatCannotBeReachedIsAnError(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.err = errors.New("unavailable")

	_, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.Error(t, err)
	assert.Empty(t, temporal.cancelled)
}

// A run in its finally handler still needs its rows: it is left to finish.
func TestEndForDelete_ARunStillCleaningUpIsNotEndedYet(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter = 1

	_, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.ErrorIs(t, err, core.ErrRunStillEnding)
	assert.Empty(t, temporal.terminated)
}

// Its row ends too: the rows may stay for another pass.
func TestEndForDelete_ARunThatIgnoresTheCancelIsTerminated(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.onTerminate = func() { temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED }

	wasOpen, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.NoError(t, err)
	assert.True(t, wasOpen)
	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
	require.Len(t, repo.casCalls, 1)
	assert.Equal(t, db.Cancelled(), repo.casCalls[0].NewStatus)
}

// The run took neither the cancel nor the terminate: it is still open.
func TestEndForDelete_ARunThatCannotBeStoppedIsAnError(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.cancelErr = errors.New("unavailable")
	temporal.terminateErr = errors.New("unavailable")

	_, err := svc.EndForDelete(context.Background(), "chat-1", "wf-1")

	require.ErrorContains(t, err, "terminate run wf-1")
}

// A run in its finally handler is terminated all the same, and its row ends.
func TestTerminateForDelete_EndsARunStillCleaningUp(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter = 1
	temporal.onTerminate = func() { temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED }

	require.NoError(t, svc.TerminateForDelete(context.Background(), "wf-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
	assert.Empty(t, temporal.cancelled)
	require.Len(t, repo.casCalls, 1)
	assert.Equal(t, db.Cancelled(), repo.casCalls[0].NewStatus)
}

// A run writes its row before it stops executing: one whose row has ended is
// terminated all the same, and keeps the ending it wrote.
func TestTerminateForDelete_EndsARunWhoseRowAlreadyEnded(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	repo.workflow.Status = db.Completed()
	temporal.onTerminate = func() { temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED }

	require.NoError(t, svc.TerminateForDelete(context.Background(), "wf-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
	assert.Empty(t, repo.casCalls)
}

// Temporal took the terminate and still has the run open: it is not ended.
func TestTerminateForDelete_ARunStillOpenIsAnError(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)

	require.ErrorContains(t, svc.TerminateForDelete(context.Background(), "wf-1"), "still open")
	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
}
