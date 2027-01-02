// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ReconcileInterval is how often every activation's projection is checked
// against its workflow's declaration.
//
// One sweep, rather than a hook on each workflow save, because a declaration
// changes through more than the draft editor: a project's .reliant/workflows
// sync from the daemon, an import, a builtin upgraded by a deploy. A hook
// would cover only the writers someone remembered; the sweep covers all of
// them. The lag it allows is bounded and only affects ROUTING (which events
// reach an integration activation) and the Temporal cron — never what a fire
// does, because every fire re-reads the declaration.
const ReconcileInterval = time.Minute

// ProjectionStore is what the reconciler reads and writes. Stores
// satisfies it.
type ProjectionStore interface {
	ListAllWorkflowTriggerActivations(ctx context.Context) ([]*core.Trigger, error)
	SetTriggerProjection(ctx context.Context, id string, p core.TriggerProjection) error
}

// ProjectionSyncer reconverges a trigger's Temporal schedule from its row.
// *Syncer satisfies it.
type ProjectionSyncer interface {
	Sync(ctx context.Context, triggerID string) error
}

// Reconciler keeps every activation's projection — the config and filter
// routing and the schedule syncer read — equal to its declaration.
type Reconciler struct {
	store     ProjectionStore
	workflows WorkflowResolver
	syncer    ProjectionSyncer
	alerting  *Alerting
	upgrader  *Upgrader
}

// WithUpgrader also moves activations of deprecated triggers onto their
// replacements (Upgrader), every UpgradeInterval, before the projections of
// that pass. nil moves none.
func (r *Reconciler) WithUpgrader(u *Upgrader) *Reconciler {
	r.upgrader = u
	return r
}

// WithAlerting also converges the control plane's alert receivers onto the
// `source: alerting` activations on every pass (Alerting.Sweep). nil, a
// deployment with no control plane, sweeps nothing.
func (r *Reconciler) WithAlerting(a *Alerting) *Reconciler {
	r.alerting = a
	return r
}

// NewReconciler builds a reconciler. syncer may be nil in a deployment with
// no schedule backend.
func NewReconciler(store ProjectionStore, workflows WorkflowResolver, syncer ProjectionSyncer) *Reconciler {
	return &Reconciler{store: store, workflows: workflows, syncer: syncer}
}

// ReconcileReport is what one pass found.
type ReconcileReport struct {
	Checked int
	Updated int
	Broken  int
}

// ReconcileAll checks every activation once. A broken activation is left as
// it is — its health and its firings report it, and re-projecting it from
// nothing would erase the schedule it last converged with. The error joins
// per-trigger failures; one bad workflow never stops the rest.
func (r *Reconciler) ReconcileAll(ctx context.Context) (ReconcileReport, error) {
	var report ReconcileReport
	activations, err := r.store.ListAllWorkflowTriggerActivations(ctx)
	if err != nil {
		return report, fmt.Errorf("list activations: %w", err)
	}
	// One request's worth of memoization: many activations of one workflow
	// parse it once per pass, and the activations of one machine's project
	// read its catalog once per pass (oneFire: launch.NewRequestResolver),
	// whichever workflows they run. Without the latter, each workflow
	// re-read its machine's whole catalog row, hundreds of KB, every minute:
	// this pass was the API server's largest CPU consumer in prod (65 CPU-s a
	// day, a third of it reading and hashing catalog rows, 2026-11-24).
	workflows := NewCachedWorkflows(oneFire(r.workflows))
	var errs []error
	for _, t := range activations {
		report.Checked++
		decl, err := ResolveDeclaration(ctx, workflows, t)
		if err != nil {
			var declErr *DeclarationError
			if errors.As(err, &declErr) {
				report.Broken++
				continue
			}
			errs = append(errs, fmt.Errorf("trigger %s: %w", t.ID, err))
			continue
		}
		p := decl.Projection(t.Params)
		// The activation's own binding (its org's GitHub App installation)
		// is not the declaration's to rewrite. Carrying it here keeps a
		// current projection from looking stale; the store keeps the row's
		// binding as of the write itself, so a binding committed after this
		// pass read t is never lost to it (SetTriggerProjection).
		p.Config = core.CarryActivationConfig(t.Config, p.Config)
		if sameConfig(p.Config, t.Config) && p.Filter == t.Filter {
			continue
		}
		if err := r.store.SetTriggerProjection(ctx, t.ID, p); err != nil {
			if errors.Is(err, core.ErrTriggerNotFound) {
				continue // deleted mid-pass
			}
			errs = append(errs, fmt.Errorf("trigger %s: write projection: %w", t.ID, err))
			continue
		}
		report.Updated++
		if r.syncer != nil && syncs(t.Kind) && !sameConfig(p.Config, t.Config) {
			if err := r.syncer.Sync(ctx, t.ID); err != nil {
				errs = append(errs, fmt.Errorf("trigger %s: reconverge schedule: %w", t.ID, err))
			}
		}
	}
	return report, errors.Join(errs...)
}

// sameConfig reports whether two stored configs say the same thing. A config
// read back from jsonb is normalized (key order, spacing), so the bytes of one
// just written rarely equal the bytes it was written from.
func sameConfig(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// Run sweeps every ReconcileInterval until ctx ends, starting immediately.
func (r *Reconciler) Run(ctx context.Context) {
	var upgraded time.Time
	for {
		// First: an activation moved onto its replacement is projected as
		// one this same pass, and its old alert receiver retired by the
		// sweep below.
		if r.upgrader != nil && time.Since(upgraded) >= UpgradeInterval {
			upgraded = time.Now()
			rep, err := r.upgrader.UpgradeAll(ctx)
			if err != nil {
				logging.WarnContext(ctx, "deprecated trigger upgrade pass had failures; the next pass retries",
					"deprecated", rep.Deprecated, "upgraded", rep.Upgraded, "kept", rep.Kept, "error", err)
			} else if rep.Upgraded > 0 {
				logging.InfoContext(ctx, "activations of deprecated triggers moved onto their replacements",
					"deprecated", rep.Deprecated, "upgraded", rep.Upgraded, "kept", rep.Kept)
			}
		}
		report, err := r.ReconcileAll(ctx)
		if err != nil {
			logging.WarnContext(ctx, "trigger declaration reconcile pass had failures; the next pass retries",
				"checked", report.Checked, "updated", report.Updated, "broken", report.Broken, "error", err)
		} else if report.Updated > 0 {
			logging.InfoContext(ctx, "trigger declarations re-projected",
				"checked", report.Checked, "updated", report.Updated, "broken", report.Broken)
		}
		// After the projections: an activation whose declaration just became
		// `source: alerting` is projected as one before its receiver is
		// reconciled.
		if r.alerting != nil {
			rep, err := r.alerting.Sweep(ctx)
			if err != nil {
				logging.WarnContext(ctx, "alert receiver sweep had failures; the next pass retries",
					"receivers", rep.Receivers, "removed", rep.Removed, "provisioned", rep.Provisioned, "refiltered", rep.Refiltered,
					"rescoped", rep.Rescoped, "unpromoted", rep.Unpromoted, "reconnected", rep.Reconnected, "error", err)
			} else if rep.Removed+rep.Provisioned+rep.Refiltered+rep.Rescoped+rep.Unpromoted+rep.Reconnected > 0 {
				logging.InfoContext(ctx, "alert receivers reconciled",
					"receivers", rep.Receivers, "removed", rep.Removed, "provisioned", rep.Provisioned, "refiltered", rep.Refiltered,
					"rescoped", rep.Rescoped, "unpromoted", rep.Unpromoted, "reconnected", rep.Reconnected)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(ReconcileInterval):
		}
	}
}

// syncs reports whether a kind is converged onto a Temporal schedule (an
// integration trigger only when it is polled, which Sync itself decides).
func syncs(kind core.TriggerKind) bool {
	return kind == core.TriggerKindSchedule || kind == core.TriggerKindIntegration
}
