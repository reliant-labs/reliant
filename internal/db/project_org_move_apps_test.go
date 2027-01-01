// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project that owns a hosted app does not move to another org: a link
// counts only while its project is in the app's org, so the app would be
// left with no project. The move's transaction and every writer of a link
// lock the project row, so neither can miss the other.

func (f *moveFixture) linkApp(org, app, projectID string) {
	f.t.Helper()
	f.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES ($1, $2, $2, $3, 'name', FALSE)`, org, app, projectID)
}

func (f *moveFixture) linkOf(app string) (projectID string) {
	f.t.Helper()
	require.NoError(f.t, f.raw.QueryRow(`SELECT project_id FROM project_hosted_apps WHERE org_id = $1 AND app_name = $2`,
		moveSrc, app).Scan(&projectID))
	return projectID
}

func TestMoveProjectOrg_RefusesWhileTheProjectOwnsAnApp(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-app", strp(moveSrc))
	// A link left in another org is not a valid one and blocks nothing.
	f.linkApp("org-elsewhere", "old", "p-app")

	apps, err := store.ProjectOwnedHostedApps(ctx, f.repo.ORM(), "p-app")
	require.NoError(t, err)
	assert.Empty(t, apps)

	move := f.prepared("p-app")
	f.linkApp(moveSrc, "shop", "p-app")
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.ErrorIs(t, err, core.ErrProjectOwnsHostedApp)
	assert.Equal(t, strp(moveSrc), f.org("projects", "p-app"), "a refused move moves nothing")
	got, err := store.GetProjectOrgMove(ctx, f.repo.ORM(), move.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ProjectOrgMoveStatePrepared, got.State)

	f.exec(`DELETE FROM project_hosted_apps WHERE org_id = $1`, moveSrc)
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, strp(moveDst), f.org("projects", "p-app"))
}

// linkers are the two paths that write a link, each choosing p-app by the
// app name its forge.yaml holds (or its remote).
var linkers = map[string]func(ctx context.Context, f *moveFixture) error{
	"LinkAppToProject": func(ctx context.Context, f *moveFixture) error {
		_, err := store.LinkAppToProject(ctx, f.repo.ORM(), store.LinkAppToProjectInput{
			OrgID: moveSrc, AppID: "app-1", AppName: "shop", OwnerUserID: moveOwner,
			Remote: "github.com/acme/shop",
		})
		return err
	},
	"EnsureProjectForApp": func(ctx context.Context, f *moveFixture) error {
		_, err := store.EnsureProjectForApp(ctx, f.repo.ORM(), store.EnsureProjectForAppInput{
			OrgID: moveSrc, UserID: moveOwner, AppName: "shop", Remote: "github.com/acme/shop",
		})
		return err
	},
}

func (f *moveFixture) appProject() {
	f.t.Helper()
	f.project("p-app", strp(moveSrc))
	f.exec(`UPDATE projects SET remote_url = 'https://github.com/acme/shop', is_git_repo = TRUE WHERE id = 'p-app'`)
}

// A link racing an org move waits for the move's lock on the project, then
// sees the project gone from the org and picks again: the app is never left
// on a project of another org.
func TestLinkingAnApp_WaitsForTheProjectsOrgMove(t *testing.T) {
	for name, link := range linkers {
		t.Run(name, func(t *testing.T) {
			f := newMoveFixture(t)
			ctx := context.Background()
			f.appProject()

			// The move's transaction, stopped before it commits.
			tx, err := f.raw.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback() })
			_, err = tx.Exec(`SELECT 1 FROM projects WHERE id = 'p-app' FOR NO KEY UPDATE`)
			require.NoError(t, err)
			_, err = tx.Exec(`UPDATE projects SET org_id = $1 WHERE id = 'p-app'`, moveDst)
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() { done <- link(ctx, f) }()
			testkit.Eventually(t, "the link waits for the project's row", func() bool {
				var waiting int
				require.NoError(t, f.raw.QueryRow(`SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND query ILIKE '%FOR SHARE%'`).Scan(&waiting))
				return waiting > 0
			})
			require.NoError(t, tx.Commit())
			require.NoError(t, testkit.Receive(t, "the link", done))

			assert.NotEqual(t, "p-app", f.linkOf("shop"), "the moved project does not get the app")
			var org string
			require.NoError(t, f.raw.QueryRow(`SELECT org_id FROM projects WHERE id = $1`, f.linkOf("shop")).Scan(&org))
			assert.Equal(t, moveSrc, org, "the app and its project are in one org")
		})
	}
}

// Moves and links of one project run together always end with the app and
// its project in one org: either the move is refused, or the app is linked
// to a project that stayed.
func TestLinkingAnApp_AndAnOrgMoveEndInOneOrg(t *testing.T) {
	testkit.Slow(t, "races a move against a link repeatedly")
	for name, link := range linkers {
		t.Run(name, func(t *testing.T) {
			for range 10 {
				f := newMoveFixture(t)
				ctx := context.Background()
				f.appProject()
				move := f.prepared("p-app")

				linked := make(chan error, 1)
				go func() { linked <- link(ctx, f) }()
				_, moveErr := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
				require.NoError(t, testkit.Receive(t, "the link", linked))
				if moveErr != nil {
					require.ErrorIs(t, moveErr, core.ErrProjectOwnsHostedApp)
				}

				var org string
				require.NoError(t, f.raw.QueryRow(`SELECT org_id FROM projects WHERE id = $1`, f.linkOf("shop")).Scan(&org))
				assert.Equal(t, moveSrc, org)
			}
		})
	}
}
