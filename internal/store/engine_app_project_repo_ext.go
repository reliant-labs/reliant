package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// EngineAppProjectName and EngineAppProjectPathPrefix name an Engine app's
// hidden app project: it has no repository and no checkout, so its path is
// a placeholder no machine resolves, unique per service account.
const (
	EngineAppProjectName       = "Engine app"
	EngineAppProjectPathPrefix = "engine-app://"
)

// EnsureEngineAppProject returns the Reliant Engine app's hidden app project
// (projects.kind = core.ProjectKindEngineApp), creating it on first use: the
// project a run the app starts without naming one is hosted in
// (dev-docs/design/reliant-engine.md §11, slice 1). userID is the app's
// service-account user and orgID its org. There is at most one per service
// account (projects_engine_app_key), so concurrent first starts share one:
// the insert does nothing on conflict and the read returns whichever won.
//
// It is private (no visibility), owned by the service account, and never
// listed (ListProjects, ListSharedProjects and ProjectCandidates leave out a
// project with a kind). An app project in another org than orgID is refused:
// a service account belongs to one org.
func EnsureEngineAppProject(ctx context.Context, db orm.Context, userID, orgID string) (*core.Project, error) {
	if userID == "" || orgID == "" {
		return nil, fmt.Errorf("engine app project: user and org are required")
	}
	now := time.Now().UTC()
	if _, err := db.Bun().NewRaw(`INSERT INTO projects
    (id, name, path, user_id, is_git_repo, is_forge, created_at, updated_at, last_active, org_id, kind)
VALUES (?0, ?1, ?2, ?3, FALSE, FALSE, ?4, ?4, ?4, ?5, ?6)
ON CONFLICT (user_id) WHERE kind = 'engine_app' DO NOTHING`,
		uuid.NewString(), EngineAppProjectName, EngineAppProjectPathPrefix+userID, userID, now, orgID,
		core.ProjectKindEngineApp).Exec(ctx); err != nil {
		return nil, fmt.Errorf("create engine app project: %w", err)
	}
	p, err := firstProject(ctx, db, orm.WhereEq(ProjectFieldUserID, userID), orm.WhereEq(ProjectFieldKind, core.ProjectKindEngineApp))
	if err != nil {
		return nil, fmt.Errorf("read engine app project: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("engine app project for %s was not created", userID)
	}
	if p.OrgID == nil || *p.OrgID != orgID {
		return nil, svcerr.FailedPrecondition("the app's project belongs to another organization")
	}
	if p.DeleteAfter != nil {
		return nil, svcerr.FailedPrecondition("the app's project is scheduled for deletion")
	}
	return p, nil
}
