// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// The worker's Engine metering: whether a run's org has Engine on, decided
// when the run's root loads, and where its node executions are reported
// (handlers.ReportNodeExecutionActivity).

// workerEngineSwitch is the Engine switch the worker meters runs by: whether
// the run's org holds the "engine" entitlement, read from the same grants as
// the api-server's EngineGate (NewEngineGate) — control-plane's
// ResolveEntitledOrgs through the token authority. It asks about the org
// alone, never a member: the worker meters an org's runs, whoever started
// them. A deployment with no control plane meters nothing.
func workerEngineSwitch(d TemporalWorkerDeps) handlers.EngineSwitch {
	src, hosted := d.Authority.(featuregate.EntitledOrgs)
	if !hosted {
		return handlers.DenyAllEngineSwitch()
	}
	return engineSwitch{orgs: featuregate.NewOrgEntitlements(src)}
}

// engineSwitch adapts featuregate's org-only entitlement to the activity's
// switch. It fails closed: an error is "off" (the run is not metered).
type engineSwitch struct{ orgs featuregate.OrgEntitlements }

func (s engineSwitch) EngineEnabled(ctx context.Context, orgID string) (bool, error) {
	on, err := s.orgs.OrgEntitled(ctx, featuregate.Engine, orgID)
	if err != nil {
		return false, err
	}
	return on, nil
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
