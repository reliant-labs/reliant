// The folders of the projects a user deleted
// (db/migrations/20261211233906_project_path_dismissals.up.sql): what keeps
// a machine's report of such a folder from creating the project again once
// the purge removed its row.
package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// ProjectPathDismissalExtra carries fields on ProjectPathDismissal that are NOT columns — computed
// values, transient state, anything derived rather than stored. ProjectPathDismissal is
// embedded on ProjectPathDismissalExtra (see project_path_dismissal_orm.go), so a field added here is a field on
// every ProjectPathDismissal value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ProjectPathDismissalExtra struct {
}

// ProjectPathDismissed reports whether userID deleted a project at path in
// any of orgKeys (an org id, "" for no org): a machine's report of the path
// must then create no project for it.
func ProjectPathDismissed(ctx context.Context, db orm.Context, userID string, orgKeys []string, path string) (bool, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(path) == "" || len(orgKeys) == 0 {
		return false, nil
	}
	var dismissed bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (
		SELECT 1 FROM project_path_dismissals WHERE user_id = ?0 AND org_key = ANY(?1) AND path = ?2)`,
		userID, pgdialect.Array(orgKeys), path).Scan(ctx, &dismissed); err != nil {
		return false, fmt.Errorf("read the path's dismissal: %w", err)
	}
	return dismissed, nil
}

// dismissDeletedProjectPaths records, in the purge's last transaction and
// before the project row goes, the folders of a project its user deleted
// (delete_after set): its creation path and every machine checkout's path,
// under the project's user and org. A project removed for any other reason
// (a create that failed half way) dismisses nothing.
func dismissDeletedProjectPaths(ctx context.Context, db orm.Context, projectID string) error {
	if _, err := db.Bun().NewRaw(`
		INSERT INTO project_path_dismissals (user_id, org_key, path)
		SELECT p.user_id, COALESCE(p.org_id, ''), x.path
		  FROM projects p
		 CROSS JOIN LATERAL (
		       SELECT p.path
		       UNION
		       SELECT pd.path FROM project_daemons pd WHERE pd.project_id = p.id AND pd.path <> ''
		 ) x
		 WHERE p.id = ?0 AND p.delete_after IS NOT NULL AND x.path <> ''
		ON CONFLICT (user_id, org_key, path) DO UPDATE SET dismissed_at = EXCLUDED.dismissed_at`, projectID).Exec(ctx); err != nil {
		return fmt.Errorf("dismiss the project's folders: %w", err)
	}
	return nil
}

// clearProjectPathDismissal deletes the dismissal of a path a project is
// being created at: an explicit create is the user wanting a project there.
func clearProjectPathDismissal(ctx context.Context, db orm.Context, userID string, orgID *string, path string) error {
	org := ""
	if orgID != nil {
		org = *orgID
	}
	if _, err := db.Bun().NewRaw(`DELETE FROM project_path_dismissals WHERE user_id = ?0 AND org_key = ?1 AND path = ?2`,
		userID, org, path).Exec(ctx); err != nil {
		return fmt.Errorf("clear the path's dismissal: %w", err)
	}
	return nil
}
