// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// A webhook trigger declared `source: alerting` is MANAGED on a deployment
// with a control plane: its sender is the control plane's alerting, which
// Reliant wires itself (triggers.Alerting). The user never sees a token —
// enabling provisions the receiver with a fresh one, disabling and deleting
// remove it, and rotating re-provisions. triggers.Alerting.Sweep converges
// whatever these writes miss. Without a control plane the trigger is a plain
// webhook and every path below is the ordinary one.

// AlertingProvisioner wires the control plane's alert receiver of a managed
// webhook trigger. *triggers.Alerting satisfies it. Provision succeeds without
// connecting a trigger whose project has nothing to receive alerts for; the
// trigger's health says so.
type AlertingProvisioner interface {
	Manages(t *core.Trigger) bool
	Provision(ctx context.Context, t *core.Trigger, keepPrevious bool) error
	Retire(ctx context.Context, triggerID string) error
}

// managed reports whether this deployment delivers to t itself.
func (s *Service) managed(t *core.Trigger) bool {
	return s.deps.Alerting != nil && s.deps.Alerting.Manages(t)
}

// provisionAlerting connects an enabled managed trigger to its org's alerts.
// keepPrevious lets the token it replaces work a little longer
// (triggers.Alerting): only for a trigger that was connected already and whose
// token nobody asked to replace.
//
// Within ManageActivation it connects only once the change is committed, too
// late for the caller to refuse it. failed then does what the caller does on an
// error here, and returns what the agent is told.
func (s *Service) provisionAlerting(ctx context.Context, t *core.Trigger, keepPrevious bool, failed func(context.Context, error) error) error {
	if queue, _ := ctx.Value(activationEffectsKey{}).(*activationEffects); queue != nil {
		queue.connect = func(ctx context.Context) error {
			if err := s.provisionAlerting(ctx, t, keepPrevious, failed); err != nil {
				return failed(ctx, err)
			}
			return nil
		}
		return nil
	}
	// Only a managed trigger reaches here, and managed needs Alerting; the
	// guard keeps that true for a caller that forgets to ask.
	if s.deps.Alerting == nil {
		return nil
	}
	// Provision's error is already what the person enabling is told; its
	// control-plane cause stays server-side.
	return svcerr.Wrap(s.deps.Alerting.Provision(ctx, t, keepPrevious))
}

// resumeNotConnected switches a resumed trigger off again: an enabled trigger
// nothing delivers to looks working and is not.
func (s *Service) resumeNotConnected(t *core.Trigger) func(context.Context, error) error {
	return func(ctx context.Context, cause error) error {
		return s.undoNotConnected(ctx, t, cause, "The automation was switched off again",
			func(ctx context.Context) error { return s.deps.TriggerWrites.EnableTrigger(ctx, t.ID, false) })
	}
}

// createNotConnected removes a trigger that was created and never connected.
func (s *Service) createNotConnected(t *core.Trigger) func(context.Context, error) error {
	return func(ctx context.Context, cause error) error {
		return s.undoNotConnected(ctx, t, cause, "The automation was not created",
			func(ctx context.Context) error { return s.deps.Triggers.RemoveTrigger(ctx, t.ID) })
	}
}

// updateNotConnected leaves the edit and the trigger as they are. Whether the
// trigger still has the receiver it had is not known here: a call that failed
// may have been applied.
func (s *Service) updateNotConnected(_ context.Context, cause error) error {
	return notConnected("The change was saved and the automation is still on, but its connection to your alerts could not be updated", cause,
		"Until that works it may get no alerts, or alerts as they were set before. Update the automation again to retry.")
}

// undoNotConnected runs undo on a context the request's end does not cancel,
// gives back the wake tokens, and says what became of the trigger.
func (s *Service) undoNotConnected(ctx context.Context, t *core.Trigger, cause error, undone string, undo func(context.Context) error) error {
	undoCtx, cancel := enableUndoContext(ctx)
	defer cancel()
	if err := undo(undoCtx); err != nil {
		// A write that reports an error may still have been applied.
		current, readErr := s.deps.Triggers.GetTrigger(undoCtx, t.ID)
		if !errors.Is(readErr, core.ErrTriggerNotFound) && (readErr != nil || current.Enabled) {
			logging.ErrorContext(ctx, "could not switch off a trigger whose alerts could not be connected",
				"trigger_id", t.ID, "error", cause, "undo_error", err)
			return notConnected("The automation is on but not connected to your alerts, and it could not be switched off again", cause,
				"Do not retry: tell the user, and ask a person to check this automation in the app.")
		}
	}
	s.releaseGrants(undoCtx, t)
	return notConnected(undone+" because it could not be connected to your alerts", cause, "")
}

// notConnected is what the agent is told: what became of the automation, the
// reason as a person enabling it in the app reads it, and what to do.
func notConnected(outcome string, cause error, next string) error {
	text := outcome + ": " + strings.TrimSuffix(svcerr.ToConnect(cause).Message(), ".") + "."
	return &tools.ActivationOutcome{Text: strings.TrimSpace(text + " " + next), Err: cause}
}

// retireAlerting disconnects a managed trigger. Best effort: the trigger is
// already paused or gone, so a delivery the control plane still makes is
// refused, and the sweep removes the receiver on its next pass.
func (s *Service) retireAlerting(ctx context.Context, triggerID string) {
	if deferActivationEffect(ctx, func(ctx context.Context) error { s.retireAlerting(ctx, triggerID); return nil }) {
		return
	}
	if s.deps.Alerting == nil {
		return
	}
	if err := s.deps.Alerting.Retire(ctx, triggerID); err != nil {
		logging.WarnContext(ctx, "could not remove a trigger's alert receiver; the reconcile sweep removes it",
			"trigger_id", triggerID, "error", err)
	}
}

// Ensure *triggers.Alerting stays an AlertingProvisioner.
var _ AlertingProvisioner = (*triggers.Alerting)(nil)
