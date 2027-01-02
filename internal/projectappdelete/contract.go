// Copyright (c) 2026 Reliant Labs

// Package projectappdelete deletes a project's hosted apps with it (owner,
// 2026-12-10). A project's delete schedules the deletion of every org app it
// holds on the control plane (ProjectAppDeletionInternalService), each with
// the app's own 7-day grace; a restore cancels exactly those; an immediate
// purge purges them now. An app another live project of the org still holds
// is kept.
//
// The calls go through an outbox (store project_app_deletions): the handler
// records what the project's delete wants for each app and tries it once in
// the request; one the control plane did not answer stays pending, and the
// worker (Converge) retries it until it does. Nothing is dropped: a control
// plane that is down, or one that predates the service, is retried. A refusal
// retrying cannot change (the actor is not an owner or admin, the app has a
// protected environment) is recorded and reported, and the app is kept.
//
// Who may delete the project is the handler's decision (authz.ProjectDelete);
// who may delete an app is the control plane's, asked fresh on every call.
package projectappdelete

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/controlplane"
)

// Status is what became of one app.
type Status string

const (
	// StatusScheduled: its deletion is scheduled (purged at PurgeAfter).
	StatusScheduled Status = "scheduled"
	// StatusPending: the control plane has not answered yet; retried.
	StatusPending Status = "pending"
	// StatusNeedsAdmin: kept, the actor is not an org owner or admin.
	StatusNeedsAdmin Status = "needs_admin"
	// StatusNeedsStepUp: kept, the app has a protected environment.
	StatusNeedsStepUp Status = "needs_step_up"
	// StatusHeldElsewhere: kept, another live project holds it.
	StatusHeldElsewhere Status = "held_by_another_project"
	// StatusAlreadyScheduled: someone else's deletion stands; left as is.
	StatusAlreadyScheduled Status = "already_scheduled"
	// StatusNotEnabled: kept, app deletion is off on the control plane.
	StatusNotEnabled Status = "not_enabled"
	// StatusCancelled: the deletion the project's delete made was cancelled.
	StatusCancelled Status = "cancelled"
	// StatusNotScheduled: a restore found no deletion of the delete's to
	// cancel (none was made, or someone else's stands).
	StatusNotScheduled Status = "not_scheduled"
	// StatusPurgeStarted: too late to cancel, the app's purge began.
	StatusPurgeStarted Status = "purge_started"
	// StatusPurging: purged now with the project.
	StatusPurging Status = "purging"
	// StatusNotHosted: the org has no app of that name (a forge.yaml never
	// deployed); nothing to do, and not reported.
	StatusNotHosted Status = "not_hosted"
	// StatusFailed: refused for another reason; Message says why.
	StatusFailed Status = "failed"
)

// AppResult is one app's part in a project's delete, restore or purge.
type AppResult struct {
	App     string
	Status  Status
	Message string
	// PurgeAfter is when the app is purged, while its deletion stands.
	PurgeAfter *time.Time
}

// Request is a project's delete (or immediate purge) of the apps it holds.
type Request struct {
	ProjectID, OrgID, ProjectName string
	// ActorUserID is the person deleting (the IdP subject): the control
	// plane decides whether they may delete the org's apps.
	ActorUserID string
	// RequestKey is the delete's idempotency key on the control plane: the
	// same for a repeat of one delete, new for the next delete.
	RequestKey string
	// Apps are the names of the apps the project holds (its own
	// forge.yamls, and the apps it owns by its stored link); an app another
	// live project holds (names, or owns by its link) is kept.
	Apps []string
}

// ControlPlane is the control plane's half (controlplane.Service is one).
type ControlPlane interface {
	ScheduleAppDeletionForProjectDelete(ctx context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error)
	CancelAppDeletionForProjectRestore(ctx context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error)
	AdvanceAppPurgeForProjectPurge(ctx context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error)
}

// Pass is what one Converge pass did.
type Pass struct {
	// Attempted rows, and how many of them are still pending after it.
	Attempted, StillPending int
	// Pruned settled rows.
	Pruned int64
}

// Service records and drives a project's app deletions.
type Service interface {
	// Delete records that r's project's delete wants each app it holds
	// deleted, except those another live project of the org holds
	// (StatusHeldElsewhere), and tries each once now. The error is only a
	// failure to record; an app the control plane did not answer is
	// StatusPending and retried by Converge.
	Delete(ctx context.Context, r Request) ([]AppResult, error)
	// Restore records that the project's restore, by actorUserID, wants the
	// deletions its delete scheduled cancelled, and tries each once now.
	Restore(ctx context.Context, projectID, actorUserID string) ([]AppResult, error)
	// PurgeNow records that r's project's immediate purge wants each app it
	// holds (but those another live project holds) purged now: scheduled
	// under the delete's key if one was made, then advanced. Tried once now.
	PurgeNow(ctx context.Context, r Request) ([]AppResult, error)
	// Converge is one pass of the worker at now: it attempts up to limit
	// pending rows that are due, moves the kept apps of up to limit deleted
	// projects to their homes and brings back those of restored ones, and
	// prunes rows settled long ago.
	Converge(ctx context.Context, now time.Time, limit int) (Pass, error)
}

// Deps are the service's collaborators.
type Deps struct {
	DB orm.Context
	// ControlPlane is nil without a hosted control plane: nothing is
	// recorded, and every call answers no apps.
	// forge:optional-dep
	ControlPlane ControlPlane
	// Now is the clock; nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
}

// New builds the service over deps.
func New(deps Deps) Service {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &service{db: deps.DB, cp: deps.ControlPlane, now: now}
}
