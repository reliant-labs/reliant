// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	cfg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

const projectFile = ".reliant/workflows/crm-sync.yaml"

// syncProject stores workflows as the project's synced catalog.
func (f *fixture) syncProject(projectID string, workflows ...cfg.StoredWorkflow) {
	f.t.Helper()
	raw, err := json.Marshal(workflows)
	require.NoError(f.t, err)
	s := string(raw)
	now := time.Now().UTC()
	require.NoError(f.t, store.UpsertProjectConfigRecord(context.Background(), f.repo.ORM(), &db.ProjectConfigRecord{
		ID: uuid.NewString(), ProjectID: projectID, DaemonID: "d", ProjectWorkflowsJSON: &s, PushedAt: now, CreatedAt: now, UpdatedAt: now,
	}))
}

func projectPrincipal(projectID, path string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: projectID, Path: path}
}

// A project workflow of the connection's org's project is granted by its
// project and file, at the digest of what the project's catalog holds; it
// matches nothing else, and a path that is not canonical is refused.
func TestAProjectWorkflowIsGrantedByProjectAndPath(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	projectID := f.project("ada", orgA)
	f.syncProject(projectID, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: projectFile, YAMLContent: workflowYAML("crm-sync", conn.ID)})
	ctx, a := f.person("ada"), f.access("ada")

	p := projectPrincipal(projectID, projectFile)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, p, "")
	require.NoError(t, err)
	require.NotEmpty(t, pv.Closure.Digest, pv.Closure.Reason)
	assert.Equal(t, projectFile, pv.Closure.Defs[0].Path)
	require.Len(t, pv.References, 2)

	g, err := f.svc.GrantWorkflow(ctx, a, conn.ID, connectiongrants.Grant{Principal: p, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	assert.Equal(t, core.WorkflowSourceProject, g.Principal.Source)
	assert.Equal(t, pv.Closure.Digest, g.Principal.Digest)

	// Editing the file moves the digest: the old grant no longer matches.
	f.syncProject(projectID, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: projectFile, YAMLContent: workflowYAML("crm-sync", conn.ID) + "# edit\n"})
	_, pv2, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, p, "")
	require.NoError(t, err)
	assert.NotEqual(t, pv.Closure.Digest, pv2.Closure.Digest)

	// A path that is not the file's one canonical spelling is refused.
	for _, bad := range []string{"./" + projectFile, ".reliant/../.reliant/workflows/crm-sync.yaml", "/" + projectFile} {
		_, _, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, projectPrincipal(projectID, bad), "")
		require.Error(t, err, bad)
		assert.Contains(t, []connect.Code{connect.CodeInvalidArgument, connect.CodeNotFound}, svcerr.Code(err), bad)
	}
	// A file the project does not hold is not found.
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, projectPrincipal(projectID, ".reliant/workflows/nope.yaml"), "")
	requireCode(t, err, connect.CodeNotFound)
}

// A project of another organization, or of someone else's, is not found for
// this connection.
func TestAProjectOfAnotherOrganizationIsNotFound(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	other := f.project("bob", orgB)
	f.syncProject(other, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: projectFile, YAMLContent: workflowYAML("crm-sync", conn.ID)})
	_, _, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, projectPrincipal(other, projectFile), "")
	requireCode(t, err, connect.CodeNotFound)
	_, err = f.svc.GrantWorkflow(f.person("ada"), f.access("ada"), conn.ID, connectiongrants.Grant{Principal: projectPrincipal(other, projectFile)})
	requireCode(t, err, connect.CodeNotFound)
}

// A nested repo's workflow is granted by the project-relative path
// ListWorkflows shows for it.
func TestANestedRepoWorkflowIsGrantedByItsListedPath(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	projectID := f.project("ada", orgA)
	nested := "control-plane/.reliant/workflows/crm.yaml"
	f.syncProject(projectID, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: nested, YAMLContent: workflowYAML("crm-sync", conn.ID)})
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, projectPrincipal(projectID, nested), "")
	require.NoError(t, err)
	require.NotEmpty(t, pv.Closure.Digest, pv.Closure.Reason)
	assert.Equal(t, nested, pv.Closure.Defs[0].Path)
	// The root's own file at the same name is a different workflow.
	_, _, err = f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, projectPrincipal(projectID, projectFile), "")
	requireCode(t, err, connect.CodeNotFound)
}
