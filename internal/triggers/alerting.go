// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/vault"
)

// A webhook trigger declared `webhook: {source: alerting}` is delivered to by
// the control plane's alerting, not by a sender the user configures
// (research/feedback-loop/AUTOPILOT_TRIGGERS.md, option B). On a hosted
// deployment Alerting wires it: enabling the activation gives it a fresh token
// and hands that token, the trigger's URL and its project's scope to the
// control plane, which provisions an Autopilot alert receiver in the owner's
// organization; disabling or deleting it removes the receiver. The token is
// never shown to anyone.
//
// The scope is the project's apps and repositories (alert_scope.go). The
// control plane reads an empty one as every environment of the organization,
// so a project with nothing to scope by is not connected: its automation stays
// on, its connection says why, and Sweep connects it once there is something.
//
// The writes happen where the user acts (TriggerService), and Sweep converges
// what they miss: a receiver whose activation is gone, paused, or no longer
// declared `source: alerting` is removed, and an enabled activation whose
// receiver is missing (a failed write, a declaration that just became
// `source: alerting`) is provisioned, and so is one whose receiver delivers
// other severities than the declaration now asks for, holds another scope than
// the project's (an app linked, moved or removed), whose last provision left
// its token pending (see connect), or whose last provision is recorded as
// failed (see Provision).

// DefaultAlertSeverities are what a `source: alerting` webhook that names no
// severities receives. Provision sends them explicitly, so the severities a
// receiver holds always equal the ones Sweep compares them with.
var DefaultAlertSeverities = []string{"critical", "error"}

// AlertReceivers is the control plane's Autopilot receiver API.
// controlplane.Service satisfies it.
type AlertReceivers interface {
	UpsertAutopilotReceiver(ctx context.Context, r controlplane.AutopilotReceiver) error
	DeleteAutopilotReceiver(ctx context.Context, activationID string) error
	ListAutopilotReceivers(ctx context.Context) ([]controlplane.ListedAutopilotReceiver, error)
}

// AlertingLocker elects the one replica that sweeps at a time. *dblock.Locker
// satisfies it.
type AlertingLocker interface {
	TryLock(ctx context.Context, key dblock.Key) (release func(), ok bool, err error)
}

// AlertingSealer seals a staged token under its owner's vault tenant, and
// opens it for the retry that hands it over again. vault.Service satisfies it.
type AlertingSealer interface {
	Seal(ctx context.Context, tenant vault.Tenant, plaintext, aad []byte) ([]byte, error)
	Open(ctx context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error)
}

// AlertingDeps is what an Alerting is built from. Plain Deps, built by hand by
// the api server's NewTriggerAlerting provider.
type AlertingDeps struct {
	// Receivers is the control plane's receiver API.
	Receivers AlertReceivers
	// Store is what provisioning reads and writes.
	Store AlertingStore
	// Sealer seals the token a provision stages.
	Sealer AlertingSealer
	// Locker elects the replica that sweeps.
	Locker AlertingLocker
	// PublicURL is this server's externally reachable base, which the
	// control plane's Alertmanager posts to.
	PublicURL string
}

// AlertingGrace is how long Sweep leaves an enabled activation without a
// receiver before provisioning it: the user's own enable writes the row
// first and the receiver a moment later, and a sweep that provisioned in
// between would rotate the token under it.
const AlertingGrace = 10 * time.Minute

// Alerting provisions and reconciles the control plane's alert receivers of
// `source: alerting` webhook triggers. A nil *Alerting (a deployment with no
// control plane) manages nothing: those triggers are plain webhooks.
type Alerting struct {
	receivers AlertReceivers
	store     AlertingStore
	sealer    AlertingSealer
	locker    AlertingLocker
	publicURL string
	now       func() time.Time
}

// NewAlerting builds the provisioner.
func NewAlerting(deps AlertingDeps) *Alerting {
	return &Alerting{receivers: deps.Receivers, store: deps.Store, sealer: deps.Sealer, locker: deps.Locker,
		publicURL: deps.PublicURL, now: time.Now}
}

// IsAlertingWebhook reports a webhook trigger declared `source: alerting`.
func IsAlertingWebhook(t *core.Trigger) bool {
	if t == nil || t.Kind != core.TriggerKindWebhook {
		return false
	}
	cfg, err := WebhookConfigFor(t)
	return err == nil && cfg.Source == core.WebhookSourceAlerting
}

// Manages reports whether this deployment delivers to t itself.
func (a *Alerting) Manages(t *core.Trigger) bool { return a != nil && IsAlertingWebhook(t) }

// connect has the control plane deliver t's org's alerts to it with a new
// token, in three writes that each leave delivery working:
//
//  1. the token is staged as pending: its hash, which the webhook receiver
//     accepts beside the current token, and the token itself, sealed;
//  2. the control plane is handed the token;
//  3. the pending token is promoted to the trigger's token.
//
// The invariant is that the control plane only ever holds the trigger's
// token or its pending one, both accepted, whichever writes failed and in
// whatever order. A pending token outlives a provision only when step 2 or 3
// failed, and then which of the two the control plane holds is unknown: step
// 2 may have failed before applying it or after, and a failed step 3 leaves
// it held but unpromoted. So a provision that finds one pending stages
// nothing and hands over that same token again (opened from its seal),
// instead of a third token that would leave neither stored hash accepting
// what the control plane holds while its handover failed. Staging is
// conditional on there being no pending token, so two provisions racing
// hand over the same one too, and promoting is conditional on the token
// still being pending, so it never drops one staged after it. Sweep
// re-provisions every receiver whose trigger is left with a pending token.
//
// The sender uses the new token only once Alertmanager has read it, so the
// token it replaces may go on working for a while
// (store.WebhookPreviousTokenGrace): keepPrevious, true when the connection is
// only renewed (an edit, a sweep). It is false when the old token must end: the
// person rotated it, or the automation was off.
//
// The scope is read first, so a provision that cannot read it, or that has
// none to send, stages nothing; the latter disconnects the trigger
// (leaveUnconnected) and returns an unconnectableError.
//
// A failure is the svcerr kind the person enabling the trigger is told, with
// the control plane's (or the store's) error kept as its cause: the remote
// verdict is never forwarded as it is.
func (a *Alerting) connect(ctx context.Context, t *core.Trigger, keepPrevious bool) error {
	scope, err := a.scope(ctx, t.ProjectID)
	if err != nil {
		return provisionError(err)
	}
	if why := scope.unconnectable(); why != "" {
		// Sweep removes a receiver this leaves behind.
		disconnected, err := a.leaveUnconnected(ctx, t.ID, keepPrevious, scope)
		if err != nil {
			logging.WarnContext(ctx, "could not remove the alert receiver of a project that cannot be connected", "trigger_id", t.ID, "error", err)
		}
		if !disconnected {
			return provisionError(err)
		}
		return why
	}
	token, hash, err := a.stagedToken(ctx, t, keepPrevious)
	if err != nil {
		return provisionError(err)
	}
	severities := alertSeveritiesOf(t)
	if err := a.receivers.UpsertAutopilotReceiver(ctx, controlplane.AutopilotReceiver{
		ActivationID: t.ID, UserID: t.UserID, URL: WebhookURL(a.publicURL, t.ID), Token: token,
		Projects: scope.projects, Repos: scope.repos, Severities: severities,
	}); err != nil {
		return provisionError(fmt.Errorf("provision alert receiver: %w", err))
	}
	if err := a.store.PromoteTriggerWebhookPendingToken(ctx, t.ID, hash); err != nil {
		return provisionError(fmt.Errorf("store the alert receiver's token: %w", err))
	}
	logging.InfoContext(ctx, "alert receiver provisioned for a trigger", "trigger_id", t.ID, "user_id", t.UserID,
		"projects", scope.projects, "repos", len(scope.repos), "severities", severities)
	if len(scope.leftOut) > 0 {
		logging.WarnContext(ctx, "left out of an alert receiver's scope what the control plane cannot store",
			"trigger_id", t.ID, "project_id", t.ProjectID, "left_out", scope.leftOut)
	}
	return nil
}

// leaveUnconnected disconnects a trigger whose project's scope cannot be sent:
// what its receiver holds is another scope, perhaps the whole organization's
// alerts. The receiver is removed. Where that fails, or the old token must end
// anyway (keepPrevious false), the trigger is given a token nobody holds, so
// nothing is delivered. Otherwise the tokens are left alone: another provision
// may be handing one over. Removing a receiver that does not exist succeeds.
// The boolean reports whether either deletion or token invalidation succeeded,
// even when the other safeguard failed.
func (a *Alerting) leaveUnconnected(ctx context.Context, triggerID string, keepPrevious bool, scope alertScope) (bool, error) {
	logging.InfoContext(ctx, "not connecting an automation to alerts", "trigger_id", triggerID,
		"reason", string(scope.unconnectable()), "left_out", scope.leftOut)
	removeErr := a.Retire(ctx, triggerID)
	if removeErr == nil && keepPrevious {
		return true, nil
	}
	_, hash, err := NewWebhookToken()
	if err != nil {
		return removeErr == nil, errors.Join(removeErr, err)
	}
	if err := a.store.SetTriggerWebhookTokenHash(ctx, triggerID, hash); err != nil {
		return removeErr == nil, errors.Join(removeErr, fmt.Errorf("end the alert receiver's old token: %w", err))
	}
	return true, removeErr
}

// stagedToken is the token this provision hands the control plane, and its
// hash: the trigger's pending token when it has one, else a fresh one staged
// now. A pending token that cannot be opened fails the provision and stays
// pending: replacing it is exactly what could leave the control plane with a
// token neither stored hash accepts.
func (a *Alerting) stagedToken(ctx context.Context, t *core.Trigger, keepPrevious bool) (string, []byte, error) {
	tenant, aad := vault.UserTenant(t.UserID), WebhookPendingTokenAAD(t.ID)
	for range 2 {
		creds, err := a.store.GetTriggerWebhookCredentials(ctx, t.ID)
		if err != nil {
			return "", nil, fmt.Errorf("read the alert receiver's token: %w", err)
		}
		if creds != nil && len(creds.PendingTokenHash) > 0 {
			plain, err := a.sealer.Open(ctx, tenant, creds.PendingTokenSealed, aad)
			if err != nil {
				return "", nil, fmt.Errorf("open the alert receiver's pending token: %w", err)
			}
			token := string(plain)
			clear(plain)
			if !WebhookTokenMatches(creds.PendingTokenHash, token) {
				return "", nil, errors.New("the alert receiver's pending token does not match its hash")
			}
			if !keepPrevious {
				// Staged for a renewal, perhaps; this one ends the old token.
				if _, err := a.store.StageTriggerWebhookPendingToken(ctx, t.ID, creds.PendingTokenHash, creds.PendingTokenSealed, false); err != nil {
					return "", nil, fmt.Errorf("end the alert receiver's old token: %w", err)
				}
			}
			return token, creds.PendingTokenHash, nil
		}
		token, hash, err := NewWebhookToken()
		if err != nil {
			return "", nil, err
		}
		sealed, err := a.sealer.Seal(ctx, tenant, []byte(token), aad)
		if err != nil {
			return "", nil, fmt.Errorf("seal the alert receiver's pending token: %w", err)
		}
		staged, err := a.store.StageTriggerWebhookPendingToken(ctx, t.ID, hash, sealed, keepPrevious)
		if err != nil {
			return "", nil, fmt.Errorf("store the alert receiver's pending token: %w", err)
		}
		if staged {
			return token, hash, nil
		}
		// Another provision staged one between the read and the write:
		// hand over that one.
	}
	return "", nil, errors.New("the alert receiver's pending token changed while it was staged")
}

// alertSeveritiesOf is the severities t's receiver delivers: its declared
// ones, else DefaultAlertSeverities.
func alertSeveritiesOf(t *core.Trigger) []string {
	if cfg, err := WebhookConfigFor(t); err == nil && len(cfg.Severities) > 0 {
		return cfg.Severities
	}
	return DefaultAlertSeverities
}

// sameSeverities reports whether a receiver delivers exactly want. A receiver
// whose severities the control plane did not report is taken as current:
// re-provisioning it on every pass would rotate its token every minute.
func sameSeverities(held, want []string) bool {
	if len(held) == 0 {
		return true
	}
	h, w := slices.Clone(held), slices.Clone(want)
	slices.Sort(h)
	slices.Sort(w)
	return slices.Equal(h, w)
}

// provisionError is a provisioning failure as the person enabling sees it.
func provisionError(err error) error {
	var refused *controlplane.AutopilotError
	var kind error
	switch {
	case errors.As(err, &refused) && refused.Reason == controlplane.ReasonAutopilotNoOrg:
		kind = svcerr.FailedPrecondition("on-call receives your organization's alerts, and your account belongs to no organization yet")
	case errors.Is(err, controlplane.ErrAutopilotUnsupported):
		kind = svcerr.Unavailable("this deployment's control plane cannot deliver alerts to automations yet")
	case errors.As(err, &refused):
		kind = svcerr.Unavailable(fmt.Sprintf("could not connect your organization's alerts: %s", refused.Message))
	default:
		kind = svcerr.Unavailable("could not connect your organization's alerts right now; try again")
	}
	return svcerr.WithCause(kind, err)
}

// Retire removes t's receiver. Removing one that does not exist succeeds.
func (a *Alerting) Retire(ctx context.Context, triggerID string) error {
	if err := a.receivers.DeleteAutopilotReceiver(ctx, triggerID); err != nil {
		return fmt.Errorf("remove alert receiver: %w", err)
	}
	return nil
}

// AlertingReport is what one sweep did.
type AlertingReport struct {
	// Skipped is true when another replica held the sweep.
	Skipped              bool
	Receivers            int
	Removed, Provisioned int
	// Refiltered counts receivers re-provisioned for changed severities.
	Refiltered int
	// Rescoped counts receivers re-provisioned because the project's apps or
	// repositories are no longer the scope they hold.
	Rescoped int
	// Unpromoted counts receivers re-provisioned because their trigger was
	// left with a pending token: a provision whose handover or promotion
	// failed.
	Unpromoted int
	// Reconnected counts receivers re-provisioned only because their last
	// provision was recorded as failed: it ended before a token was staged.
	Reconnected int
}

// Sweep converges the control plane's receivers onto the enabled
// `source: alerting` activations. The receivers are listed BEFORE the
// activations: a receiver written after the listing is simply not seen,
// whereas one listed after an activation it belongs to was read would look
// orphaned and be removed.
func (a *Alerting) Sweep(ctx context.Context) (AlertingReport, error) {
	var report AlertingReport
	release, ok, err := a.locker.TryLock(ctx, dblock.AlertReceivers)
	if err != nil {
		return report, fmt.Errorf("alert receiver sweep lock: %w", err)
	}
	if !ok {
		report.Skipped = true
		return report, nil
	}
	defer release()
	ctx, announced := chatupdates.WithInboxPassBudget(ctx)
	defer announced()

	// What is recorded decides only what the owner reads and what is repeated
	// sooner, so the sweep goes on without it.
	failed := map[string]bool{}
	if err := a.store.ForgetAlertConnections(ctx); err != nil {
		logging.WarnContext(ctx, "could not forget the alert connections of triggers that are off", "error", err)
	}
	if ids, err := a.store.ListFailedAlertConnections(ctx); err != nil {
		logging.WarnContext(ctx, "could not list the failed alert connections", "error", err)
	} else {
		for _, id := range ids {
			failed[id] = true
		}
	}

	have, err := a.receivers.ListAutopilotReceivers(ctx)
	if err != nil {
		if errors.Is(err, controlplane.ErrAutopilotUnsupported) {
			return report, nil // an older control plane: nothing to converge
		}
		return report, fmt.Errorf("list alert receivers: %w", err)
	}
	report.Receivers = len(have)
	activations, err := a.store.ListAllWorkflowTriggerActivations(ctx)
	if err != nil {
		return report, fmt.Errorf("list activations: %w", err)
	}
	want := map[string]*core.Trigger{}
	for _, t := range activations {
		if t.Enabled && IsAlertingWebhook(t) {
			want[t.ID] = t
		}
	}

	var errs []error
	held := map[string]controlplane.ListedAutopilotReceiver{} // by activation id
	for _, r := range have {
		id := r.ActivationID
		held[id] = r
		if want[id] != nil {
			continue
		}
		if err := a.Retire(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("trigger %s: %w", id, err))
			continue
		}
		report.Removed++
		logging.InfoContext(ctx, "removed an alert receiver whose trigger is gone, paused or no longer alerting", "trigger_id", id)
	}
	// A receiver is (re)provisioned when it is missing, when it delivers
	// other severities than the declaration asks for now (the reconciler
	// re-projected an edited declaration, which no one's enable provisioned),
	// when it holds another scope than the project's now (nothing else
	// re-sends one when an app is linked or moved), or when its trigger was
	// left with a pending token (a provision whose handover or promotion
	// failed: which token the control plane holds is then unknown, and only a
	// provision that completes settles it; it hands over the same pending
	// token, so retrying rotates nothing). All wait out the grace, which the
	// re-projection and each token write restart.
	// One whose last provision is recorded as failed is repeated on every
	// pass without the grace: that provision is over, and its owner is told
	// of the failure until one succeeds.
	cutoff := a.now().Add(-AlertingGrace)
	for id, t := range want {
		if t.UpdatedAt.After(cutoff) && !failed[id] {
			continue
		}
		receiver, isHeld := held[id]
		// Read before any token is staged: one that cannot be connected is
		// looked at on every pass, and must not be given a token each time.
		scope, err := a.scope(ctx, t.ProjectID)
		if err != nil {
			errs = append(errs, fmt.Errorf("trigger %s: %w", id, err))
			if !isHeld {
				_ = a.recordAttempt(ctx, t, func() error { return provisionError(err) })
			}
			continue
		}
		if why := scope.unconnectable(); why != "" {
			_ = a.recordAttempt(ctx, t, func() error {
				if !isHeld {
					return why
				}
				disconnected, err := a.leaveUnconnected(ctx, id, true, scope)
				if err != nil {
					errs = append(errs, fmt.Errorf("trigger %s: %w", id, err))
					if !disconnected {
						return provisionError(err)
					}
					return why
				}
				report.Removed++
				logging.InfoContext(ctx, "removed an alert receiver whose project cannot be connected", "trigger_id", id, "reason", string(why))
				return why
			})
			continue
		}
		stale := isHeld && !sameSeverities(receiver.Severities, alertSeveritiesOf(t))
		rescoped := isHeld && !scope.heldBy(receiver)
		unpromoted := false
		if isHeld && !stale && !rescoped {
			creds, err := a.store.GetTriggerWebhookCredentials(ctx, id)
			if err != nil {
				errs = append(errs, fmt.Errorf("trigger %s: read its token: %w", id, err))
				continue
			}
			if unpromoted = creds != nil && len(creds.PendingTokenHash) > 0; !unpromoted && !failed[id] {
				continue
			}
		}
		// One with no receiver was off, or never connected: its token ends.
		if err := a.Provision(ctx, t, isHeld); err != nil {
			var refused *controlplane.AutopilotError
			if errors.As(err, &refused) && refused.Reason == controlplane.ReasonAutopilotNoOrg {
				continue // the owner has no organization yet; nothing to receive
			}
			errs = append(errs, fmt.Errorf("trigger %s: %w", id, err))
			continue
		}
		switch {
		case stale:
			report.Refiltered++
			logging.InfoContext(ctx, "re-provisioned an alert receiver whose severities the declaration changed",
				"trigger_id", id, "had", receiver.Severities, "now", alertSeveritiesOf(t))
		case rescoped:
			report.Rescoped++
			logging.InfoContext(ctx, "re-provisioned an alert receiver whose project's apps or repositories changed",
				"trigger_id", id, "had_projects", receiver.Projects, "had_repos", receiver.Repos)
		case unpromoted:
			report.Unpromoted++
			logging.InfoContext(ctx, "re-provisioned an alert receiver whose last token was never promoted", "trigger_id", id)
		case isHeld:
			report.Reconnected++
			logging.InfoContext(ctx, "re-provisioned an alert receiver whose last provision had failed", "trigger_id", id)
		default:
			report.Provisioned++
		}
	}
	return report, errors.Join(errs...)
}
