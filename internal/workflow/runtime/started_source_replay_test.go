// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Record the pre-change root-load/started-status sequence, without a version
// marker, followed by a timer command. Replay must still reach that timer after
// the source-carrying status exhausts its three retryable attempts.
func startedSourceReplayProbe(legacy bool) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		var loaded LoadedWorkflow
		if err := workflow.ExecuteActivity(ac, "ActivityLoadWorkflow", types.LoadWorkflowInput{Root: true}).Get(ctx, &loaded); err != nil {
			return err
		}
		opts := &workflowStatusOpts{WorkflowSource: loaded.WorkflowSource}
		var statusErr error
		if legacy {
			// Before this PR every started status used the three-attempt ladder.
			ac = workflow.WithActivityOptions(ctx, workflowStatusActivityOptions("started"))
			statusErr = workflow.ExecuteActivity(ac, "WorkflowStatus", map[string]interface{}{
				"status": "started", "workflow_source": json.RawMessage(loaded.WorkflowSource),
			}).Get(ctx, nil)
		} else {
			statusErr = notifyWorkflowStatus(ctx, "chat", "run", "root", "started", "", "", opts)
			if statusErr != nil && startedSourceFailureHandling(ctx) &&
				(isWorkflowSourceStale(statusErr) || (len(loaded.WorkflowSource) > 0 && statusRanOutOfBudget(statusErr))) {
				return fmt.Errorf("source failure stopped legacy continuation: %w", statusErr)
			}
		}
		if !statusRanOutOfBudget(statusErr) {
			return fmt.Errorf("expected exhausted retryable status, got %v", statusErr)
		}
		return workflow.Sleep(ctx, time.Millisecond)
	}
}

func TestStartedSourceFailureReplaysLegacyRootContinuation(t *testing.T) {
	s := startCANProbeServer(t)
	const name = "legacy-started-source"
	w := worker.New(s.client, name, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(startedSourceReplayProbe(true), workflow.RegisterOptions{Name: name})
	w.RegisterActivityWithOptions(func(_ context.Context, in types.LoadWorkflowInput) (LoadedWorkflow, error) {
		if !in.Root {
			return LoadedWorkflow{}, fmt.Errorf("expected root load")
		}
		return LoadedWorkflow{WorkflowSource: json.RawMessage(`{"kind":"machine","root":{"ref":"root","source":"project"}}`)}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	var attempts int
	w.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) error {
		attempts++
		if in["status"] != "started" || in["workflow_source"] == nil {
			return temporal.NewNonRetryableApplicationError("expected source-carrying started status", "bad-input", nil)
		}
		return temporal.NewApplicationError("database unavailable", DatabaseUnavailableErrType)
	}, activity.RegisterOptions{Name: "WorkflowStatus"})
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: name, TaskQueue: name, WorkflowExecutionTimeout: time.Minute,
	}, name)
	require.NoError(t, err)
	require.NoError(t, run.Get(context.Background(), nil))
	require.Equal(t, 3, attempts)
	h := s.history(run.GetID(), run.GetRunID())
	for _, event := range h.Events {
		require.Nil(t, event.GetMarkerRecordedEventAttributes(), "pre-change history has no version marker")
	}
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(startedSourceReplayProbe(false), workflow.RegisterOptions{Name: name})
	require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h))
}
