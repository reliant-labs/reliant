package project

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// Tags are the project's owner's to set; they are normalized, and an org's
// tag counts cover only the projects the caller may read.
func TestProjectTags(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Repo: repo, Projects: projectaccesstest.For(repo), Orgs: f.Membership})))
	set := func(ctx context.Context, id string, tags ...string) (*reliantv1.SetProjectTagsResponse, error) {
		resp, err := svc.SetProjectTags(ctx, connect.NewRequest(&reliantv1.SetProjectTagsRequest{ProjectId: id, Tags: tags}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	counts := func(ctx context.Context) map[string]int32 {
		t.Helper()
		resp, err := svc.ListProjectTags(ctx, connect.NewRequest(&reliantv1.ListProjectTagsRequest{}))
		require.NoError(t, err)
		out := map[string]int32{}
		for _, c := range resp.Msg.Tags {
			out[c.GetTag()] = c.GetProjectCount()
		}
		return out
	}

	got, err := set(f.Owner, f.ProjectID, " Team:Mobile ", "kind:expo", "team:mobile")
	require.NoError(t, err)
	assert.Equal(t, []string{"kind:expo", "team:mobile"}, got.GetTags(), "trimmed, lower-cased, once each, sorted")

	// The project reads its tags back, a viewer included.
	read, err := svc.GetProject(f.Viewer, connect.NewRequest(&reliantv1.GetProjectRequest{ProjectId: f.ProjectID}))
	require.NoError(t, err)
	assert.Equal(t, []string{"kind:expo", "team:mobile"}, read.Msg.Project.GetTags())

	// Only whoever may change the project sets them.
	for _, ctx := range []context.Context{f.Viewer, f.Admin, f.Outsider} {
		_, err := set(ctx, f.ProjectID, "team:web")
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	}
	_, err = set(f.Owner, f.ProjectID, "mobile")
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a tag is key:value")

	// A private project of the owner's, tagged: the owner counts it, nobody
	// else does.
	org := viewertest.OrgID
	now := time.Now().UTC()
	require.NoError(t, repo.CreateProject(context.Background(), &db.Project{
		ID: "private-tagged", UserID: f.OwnerID, OrgID: &org, Name: "Private", Path: "/p",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err = set(f.Owner, "private-tagged", "team:mobile")
	require.NoError(t, err)

	assert.Equal(t, map[string]int32{"kind:expo": 1, "team:mobile": 2}, counts(f.Owner))
	assert.Equal(t, map[string]int32{"kind:expo": 1, "team:mobile": 1}, counts(f.Viewer))
	assert.Empty(t, counts(f.Outsider), "another org's member counts its own org's tags")

	// An empty list clears them.
	got, err = set(f.Owner, f.ProjectID)
	require.NoError(t, err)
	assert.Empty(t, got.GetTags())
	assert.Equal(t, map[string]int32{"team:mobile": 1}, counts(f.Owner))
}
