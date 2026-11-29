// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// The legacy probe records the pre-change command sequence: a parallel
// iteration's declared failure was continued past without recording an attempt
// or a version marker. A timer after settlement makes an extra activity command
// observable to the replayer, not merely an unexecuted end-of-history command.
func loopContinueProbe(legacy bool) func(workflow.Context) (string, error) {
	return func(ctx workflow.Context) (string, error) {
		if !legacy {
			rec := &failureRecorder{}
			ctx = withFailureRecorder(ctx, rec)
			e := &InlineLoopExecutor{
				loopID: "each", workflowID: "legacy-loop", logger: workflow.GetLogger(ctx),
				loopStep: &core.TriggeredNode{Node: &pb.Node{
					Args: &pb.Node_Loop{Loop: &pb.LoopArgs{
						PropagateOutcome: true, OnFailure: "continue",
					}},
				}},
			}
			if version := workflow.GetVersion(ctx, loopDeclaredFailureRecordChangeID, workflow.DefaultVersion, 1); version != workflow.DefaultVersion {
				return "", fmt.Errorf("legacy replay must use DefaultVersion, got %v", version)
			}
			if err := e.settleIterationOutcome(ctx, bodyVerdict{outcome: model.OutcomeFailure, node: "blocked"}, 1, true); err != nil {
				return "", fmt.Errorf("legacy iteration must continue without propagating failure: %w", err)
			}
			if rec.set {
				return "", fmt.Errorf("legacy iteration must not record a failed node: %s", rec.nodePath)
			}
		}
		if err := workflow.Sleep(ctx, time.Millisecond); err != nil {
			return "", err
		}
		return "continued", nil
	}
}

func TestLoopDeclaredFailureReplaysLegacyPropagatedContinue(t *testing.T) {
	s := startCANProbeServer(t)
	const name = "loop-continue-probe"
	w := worker.New(s.client, name, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(loopContinueProbe(true), workflow.RegisterOptions{Name: name})
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: name, TaskQueue: name, WorkflowExecutionTimeout: time.Minute,
	}, name)
	require.NoError(t, err)
	var result string
	require.NoError(t, run.Get(context.Background(), &result))
	require.Equal(t, "continued", result)
	h := s.history(run.GetID(), run.GetRunID())
	for _, event := range h.Events {
		require.Nil(t, event.GetMarkerRecordedEventAttributes(), "legacy history must not contain a version marker")
		require.Nil(t, event.GetActivityTaskScheduledEventAttributes(), "legacy history must not record a failed attempt")
	}
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(loopContinueProbe(false), workflow.RegisterOptions{Name: name})
	require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h))
}
