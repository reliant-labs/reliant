// Copyright (c) 2027 Reliant Labs

package project

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A person named on a private project (project_members) reads its card, by id
// and in the Projects list, and changes nothing; another member reads nothing.
func TestPersonNamedOnAProjectReadsItsCard(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	o := repo.ORM()
	svc := NewTestProject(t, WithProjectDeps(Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Repo: rowreads.WithRepo(repo), Projects: projectaccesstest.For(repo), Orgs: f.Membership,
		ProjectRows: store.NewProjectExtStore(o), Lookups: store.NewProjectExtStore(o),
		Machines: store.NewDaemonExtStore(o), Repos: store.NewRepoExtStore(o),
		Installs: store.NewProjectDaemonExtStore(o), Detachments: store.NewProjectDaemonDetachmentExtStore(o),
		ProjectConfigs: store.NewProjectConfigExtStore(o), Shared: store.NewShareEventExtStore(o),
		// Neither read reaches these.
		Purges: &MockProjectPurges{}, Merges: &MockProjectMerges{}, Ledger: &MockMoveLedger{},
	}))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		require.NoError(t, err, q)
	}
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.ViewerID, f.OwnerID)

	get := func(ctx context.Context) (*reliantv1.Project, error) {
		resp, err := svc.GetProject(ctx, connect.NewRequest(&reliantv1.GetProjectRequest{ProjectId: f.ProjectID}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Project, nil
	}
	listed := func(ctx context.Context) []string {
		t.Helper()
		resp, err := svc.ListProjectsWithApps(ctx, connect.NewRequest(&reliantv1.ListProjectsWithAppsRequest{}))
		require.NoError(t, err)
		ids := []string{}
		for _, p := range resp.Msg.Projects {
			ids = append(ids, p.Project.GetId())
		}
		return ids
	}

	p, err := get(f.Viewer)
	require.NoError(t, err)
	assert.True(t, p.GetViewerAccess())
	assert.Empty(t, p.GetPath())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE, p.GetVisibility())
	assert.Equal(t, []string{f.ProjectID}, listed(f.Viewer))

	_, err = get(f.Admin)
	assert.Error(t, err, "a member who was not named")
	assert.Empty(t, listed(f.Admin))

	_, err = svc.UpdateProject(f.Viewer, connect.NewRequest(&reliantv1.UpdateProjectRequest{ProjectId: f.ProjectID}))
	require.Error(t, err)
	assert.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, svcerr.Code(err), "%v", err)
}
