package controlplane

import (
	"context"
	"errors"
	"time"
)

// Control-plane's half of deleting a project's hosted apps with it (owner,
// 2026-12-10; ProjectAppDeletionInternalService, testdata/
// project_app_deletion_internal.proto). The service is withheld from the
// exported contract, so this speaks Connect unary over plain HTTP+JSON, signed
// with this process's internal-service identity (Deps.Sign), as the project
// move does. Every rpc is idempotent by the request key.
const (
	projectAppDeletionSchedulePath = "/controlplane.v1.ProjectAppDeletionInternalService/ScheduleAppDeletionForProjectDelete"
	projectAppDeletionCancelPath   = "/controlplane.v1.ProjectAppDeletionInternalService/CancelAppDeletionForProjectRestore"
	projectAppDeletionAdvancePath  = "/controlplane.v1.ProjectAppDeletionInternalService/AdvanceAppPurgeForProjectPurge"
)

// Reasons control-plane refuses an app's deletion for a project for
// (x-forge-error-reason).
const (
	ReasonAppDeletionAdminRequired        = "app_deletion_admin_required"
	ReasonAppDeletionActorNotLive         = "actor_not_live"
	ReasonAppDeletionAppNotFound          = "app_not_found"
	ReasonAppDeletionProtectedEnvironment = "app_protected_environment"
	ReasonAppDeletionDisabled             = "app_deletion_disabled"
	ReasonAppDeletionPurgeStarted         = "app_purge_started"
)

// ProjectAppDeletionOutcome is what control-plane did with one call
// (ProjectAppDeletionOutcome, without its prefix).
type ProjectAppDeletionOutcome string

const (
	// AppDeletionScheduled: this request's deletion is scheduled.
	AppDeletionScheduled ProjectAppDeletionOutcome = "SCHEDULED"
	// AppDeletionAlreadyScheduled: the app was already scheduled by someone
	// else (or its purge began); left as it was.
	AppDeletionAlreadyScheduled ProjectAppDeletionOutcome = "ALREADY_SCHEDULED"
	// AppDeletionCancelled: this request's deletion was cancelled.
	AppDeletionCancelled ProjectAppDeletionOutcome = "CANCELLED"
	// AppDeletionNotThisRequest: nothing this request made to act on.
	AppDeletionNotThisRequest ProjectAppDeletionOutcome = "NOT_THIS_REQUEST"
	// AppDeletionPurgeAdvanced: this request's deletion purges now.
	AppDeletionPurgeAdvanced ProjectAppDeletionOutcome = "PURGE_ADVANCED"
)

// ProjectAppDeletionCall names one app of one project's delete.
type ProjectAppDeletionCall struct {
	OrgID, App, ProjectID string
	// RequestKey is the delete's idempotency key.
	RequestKey string
	// ActorUserID is the person acting (the IdP subject).
	ActorUserID string
	// ProjectName is for the activity event only.
	ProjectName string
}

// ProjectAppDeletionResult is control-plane's answer.
type ProjectAppDeletionResult struct {
	Outcome ProjectAppDeletionOutcome
	// PurgeAfter is when the app is purged, while a deletion stands.
	PurgeAfter *time.Time
}

// ScheduleAppDeletionForProjectDelete schedules the app's deletion as the
// project's delete, actor an owner or admin of the org (checked there).
func (c *client) ScheduleAppDeletionForProjectDelete(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error) {
	return c.projectAppDeletionCall(ctx, projectAppDeletionSchedulePath, call)
}

// CancelAppDeletionForProjectRestore cancels the deletion this request made.
func (c *client) CancelAppDeletionForProjectRestore(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error) {
	return c.projectAppDeletionCall(ctx, projectAppDeletionCancelPath, call)
}

// AdvanceAppPurgeForProjectPurge purges now the deletion this request made.
func (c *client) AdvanceAppPurgeForProjectPurge(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error) {
	return c.projectAppDeletionCall(ctx, projectAppDeletionAdvancePath, call)
}

func (c *client) projectAppDeletionCall(ctx context.Context, path string, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error) {
	in := map[string]any{
		"orgId": call.OrgID, "app": call.App, "projectId": call.ProjectID,
		"requestKey": call.RequestKey, "actorUserId": call.ActorUserID, "projectName": call.ProjectName,
	}
	var out struct {
		Outcome    string     `json:"outcome"`
		PurgeAfter *time.Time `json:"purgeAfter"`
	}
	if err := c.internalCall(ctx, path, in, &out, 1<<16); err != nil {
		if errors.Is(err, ErrProjectOrgMoveUnsupported) {
			return ProjectAppDeletionResult{}, ErrProjectAppDeletionUnsupported
		}
		return ProjectAppDeletionResult{}, err
	}
	const prefix = "PROJECT_APP_DELETION_OUTCOME_"
	outcome := out.Outcome
	if len(outcome) > len(prefix) && outcome[:len(prefix)] == prefix {
		outcome = outcome[len(prefix):]
	}
	return ProjectAppDeletionResult{Outcome: ProjectAppDeletionOutcome(outcome), PurgeAfter: out.PurgeAfter}, nil
}

// ErrProjectAppDeletionUnsupported is a control plane without the service (one
// that predates it answers Unimplemented), or an adapter with no
// internal-service identity. A deletion waiting on it is retried, never
// dropped: the service arrives with control-plane's next release.
var ErrProjectAppDeletionUnsupported = errors.New("controlplane: deleting a project's apps is not available")
