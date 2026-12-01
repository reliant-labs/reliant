// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// The worker's Engine metering: whether a run's org has Engine on, decided
// when the run's root loads, and where its node executions are reported
// (handlers.ReportNodeExecutionActivity).

// workerEngineSwitch is the Engine switch the worker meters runs by. Engine
// is off for every org until the switch exists.
// TODO(engine stream 1): wire the Engine feature switch here.
func workerEngineSwitch() handlers.EngineSwitch {
	return handlers.DenyAllEngineSwitch()
}

// engineNodeExecutions is the control plane as the worker's reporter of
// Engine node executions: nil (report nothing) without a control plane, or
// without the internal-service identity its metering service requires — a
// self-hosted deployment meters nothing.
func engineNodeExecutions(d TemporalWorkerDeps) handlers.NodeExecutionReporter {
	if d.Router == nil || d.Router.ControlPlane == nil {
		return nil
	}
	if ControlPlaneEndpoint(d.ControlPlane).InternalServiceSecret == "" {
		return nil
	}
	return engineNodeReporter{cp: d.Router.ControlPlane}
}

// engineNodeReporter adapts controlplane.Service.ReportNodeExecution to the
// activity's vendor-neutral reporter: control-plane's outcomes by name, and
// its errors sorted into final (no metering service, a refused report) and
// transient (everything else, which the activity retries).
type engineNodeReporter struct{ cp controlplane.Service }

func (r engineNodeReporter) ReportNodeExecution(ctx context.Context, in handlers.ReportNodeExecutionInput) (handlers.NodeExecutionOutcome, int64, error) {
	receipt, err := r.cp.ReportNodeExecution(ctx, controlplane.NodeExecutionReport{
		OrgID:       in.OrgID,
		RunID:       in.RunID,
		NodeID:      in.NodeID,
		Attempt:     int64(in.Attempt),
		NodeType:    in.NodeType,
		WorkflowRef: in.WorkflowRef,
		EndUserID:   in.EndUserID,
		EngineAppID: in.EngineAppID,
		ExecutedAt:  in.ExecutedAt,
	})
	switch {
	case errors.Is(err, controlplane.ErrEngineMeteringUnsupported):
		return "", 0, fmt.Errorf("%w: %w", handlers.ErrNodeMeteringUnavailable, err)
	case err != nil && !controlplane.NodeExecutionReportRetryable(err):
		return "", 0, fmt.Errorf("%w: %w", handlers.ErrNodeReportRefused, err)
	case err != nil:
		return "", 0, err
	}
	return nodeExecutionOutcome(receipt.Outcome), receipt.ChargedUSDNanos, nil
}

func nodeExecutionOutcome(o controlplane.NodeExecutionOutcome) handlers.NodeExecutionOutcome {
	switch o {
	case controlplane.NodeExecutionCharged:
		return handlers.NodeExecutionCharged
	case controlplane.NodeExecutionAlreadyReported:
		return handlers.NodeExecutionAlreadyReported
	case controlplane.NodeExecutionDrained:
		return handlers.NodeExecutionDrained
	case controlplane.NodeExecutionRateNotConfigured:
		return handlers.NodeExecutionRateNotConfigured
	default:
		return handlers.NodeExecutionUnknown
	}
}
