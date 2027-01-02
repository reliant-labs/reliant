// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Whether a managed alerting webhook could be connected to its organization's
// alerts is recorded in its registration (core.TriggerProviderAlerts). An
// automation nothing delivers to has no firings, so without it one the sweep
// fails to connect would look healthy.
//
// Every attempt records its own result, ordered by when it began: an older
// attempt that ends late never overwrites a newer one. Two attempts may still
// reach the control plane in the other order, so Sweep repeats every connection
// recorded as failed, and only an attempt that succeeds clears it.

// What the owner reads. A failed attempt may have left the connection the
// automation had, so none of those says that no alert arrives; the two for a
// project that cannot be connected do, because its receiver is removed. An
// error's own text goes only to the log.
const (
	alertsNotConnected = "Alerts may not be arriving: this automation could not be connected to your organization's alerts. Reliant keeps trying."
	alertsNoOrg        = "Alerts may not be arriving: your account belongs to no organization. Reliant connects them once you join or create one."
	alertsUnsupported  = "Alerts may not be arriving: this deployment cannot deliver alerts to automations."

	alertsNoScope unconnectableError = "No alerts yet: this project has no app or repository. Reliant connects them once it has one."
	// The control plane stores at most maxAlertScopeValues of each.
	alertsScopeTooLarge unconnectableError = "No alerts: this project has more than 50 apps or more than 50 repositories, more than an automation can receive alerts for."
)

// unconnectableError is why a project's scope cannot be sent, as the sentence
// its automation's owner reads. Nothing is wrong with the control plane, and the
// automation stays on.
type unconnectableError string

func (u unconnectableError) Error() string { return string(u) }

// AlertConnectionInboxAfter is how long a connection must have failed before
// its owner's Inbox lists it: most failures are over at the next sweep.
const AlertConnectionInboxAfter = 10 * time.Minute

// alertConnectionRecordBudget bounds recording one attempt, which goes on when
// the request that made it has ended.
const alertConnectionRecordBudget = 5 * time.Second

// alertConnectionFailure is the sentence for a failed attempt, "" for none.
func alertConnectionFailure(err error) string {
	var refused *controlplane.AutopilotError
	var why unconnectableError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &why):
		return string(why)
	case errors.As(err, &refused) && refused.Reason == controlplane.ReasonAutopilotNoOrg:
		return alertsNoOrg
	case errors.Is(err, controlplane.ErrAutopilotUnsupported):
		return alertsUnsupported
	default:
		return alertsNotConnected
	}
}

// Provision connects t to its organization's alerts (connect) and records how
// that went. A project that cannot be connected is no error: the automation may
// be turned on, and its connection says why nothing arrives yet.
func (a *Alerting) Provision(ctx context.Context, t *core.Trigger, keepPrevious bool) error {
	err := a.recordAttempt(ctx, t, func() error { return a.connect(ctx, t, keepPrevious) })
	var why unconnectableError
	if errors.As(err, &why) {
		return nil
	}
	return err
}

// recordAttempt runs one attempt to connect t, records its result and returns
// its error. A failure to record it changes nothing about the connection and is
// only logged.
func (a *Alerting) recordAttempt(ctx context.Context, t *core.Trigger, attempt func() error) error {
	started, clockErr := a.store.AlertConnectionClock(ctx)
	err := attempt()
	if clockErr != nil {
		logging.WarnContext(ctx, "could not record a trigger's alert connection", "trigger_id", t.ID, "error", clockErr)
		return err
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), alertConnectionRecordBudget)
	defer cancel()
	write, recordErr := a.store.RecordAlertConnection(recordCtx, t.ID, started, alertConnectionFailure(err))
	switch {
	case recordErr != nil:
		logging.WarnContext(ctx, "could not record a trigger's alert connection", "trigger_id", t.ID, "error", recordErr)
	case err != nil && write.After != nil && (write.Before == nil || write.Before.Status != write.After.Status):
		logging.WarnContext(ctx, "a trigger could not be connected to its organization's alerts", "trigger_id", t.ID, "error", err)
	}
	return err
}

// AlertConnectionFailed reports whether t is on and its last attempt to connect
// to its organization's alerts failed.
func AlertConnectionFailed(t *core.Trigger, reg *core.TriggerRegistration) bool {
	return t != nil && reg != nil && t.Enabled && reg.Provider == core.TriggerProviderAlerts &&
		reg.Status == core.TriggerRegistrationError && IsAlertingWebhook(t)
}

// WithAlertConnection folds a failed alert connection into health: at least
// DEGRADED, saying so. The detail is the connection's even when an earlier run
// failed, because the connection is what is wrong now; a FAILING streak of runs
// keeps its own. Any other trigger's health is unchanged.
func WithAlertConnection(health *reliantv1.TriggerHealth, t *core.Trigger, reg *core.TriggerRegistration) *reliantv1.TriggerHealth {
	if health == nil || !AlertConnectionFailed(t, reg) || health.Status == reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_FAILING {
		return health
	}
	health.Status = reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED
	health.LastFailureDetail = reg.StatusDetail
	return health
}

// AlertConnectionInboxHealth is the health an Inbox item about t's alert
// connection shows, or nil when there is none: the connection works, t is off,
// or it has not failed for AlertConnectionInboxAfter yet.
func AlertConnectionInboxHealth(t *core.Trigger, reg *core.TriggerRegistration, now time.Time) *reliantv1.TriggerHealth {
	if !AlertConnectionFailed(t, reg) || now.Sub(reg.StatusSince) < AlertConnectionInboxAfter {
		return nil
	}
	return &reliantv1.TriggerHealth{
		Status:            reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED,
		LastFailureDetail: reg.StatusDetail,
	}
}

// alertConnectionMovesInbox reports whether w added the owner's Inbox item or
// took it away. The item appears by time alone, so the first write after that
// moment announces it.
func alertConnectionMovesInbox(w core.AlertConnectionWrite) bool {
	if w.Before == nil || w.After == nil || w.Before.Status != core.TriggerRegistrationError {
		return false
	}
	listed := w.After.At.Sub(w.Before.Since) >= AlertConnectionInboxAfter
	if w.After.Status == core.TriggerRegistrationError {
		return listed && w.Before.At.Sub(w.Before.Since) < AlertConnectionInboxAfter
	}
	return listed
}
