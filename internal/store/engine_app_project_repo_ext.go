package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// EngineAppProjectName and EngineAppProjectPathPrefix name an Engine app's
// hidden app project: it has no repository and no checkout, so its path is
// a placeholder no machine resolves, unique per service account.
const (
	EngineAppProjectName       = "Engine app"
	EngineAppProjectPathPrefix = "engine-app://"
	engineAppWorktreeName      = "main"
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
	// Every chat binds to a worktree, and nothing else makes a project's main
	// one: the project has no checkout, so its main worktree is a placeholder
	// row (a no-machine run never resolves it). Idempotent, so every ensure
	// repairs a project whose first start died between the two inserts.
	if _, err := db.Bun().NewRaw(`INSERT INTO worktrees
    (id, name, path, branch, base_branch, project_id, status, created_at, updated_at, last_active, is_main)
SELECT ?0, ?1, ?2, ?1, ?1, p.id, ?3, ?4, ?4, ?4, TRUE
  FROM projects p
 WHERE p.id = ?5
   AND NOT EXISTS (SELECT 1 FROM worktrees w WHERE w.project_id = p.id AND w.is_main AND w.deleted_at IS NULL)
ON CONFLICT DO NOTHING`,
		uuid.NewString(), engineAppWorktreeName, p.Path, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), now, p.ID).Exec(ctx); err != nil {
		return nil, fmt.Errorf("create engine app project worktree: %w", err)
	}
	if p.OrgID == nil || *p.OrgID != orgID {
		return nil, svcerr.FailedPrecondition("the app's project belongs to another organization")
	}
	if p.DeleteAfter != nil {
		return nil, svcerr.FailedPrecondition("the app's project is scheduled for deletion")
	}
	return p, nil
}
