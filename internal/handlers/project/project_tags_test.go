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
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// Tags are the project's owner's to set; they are normalized, and an org's
// tag counts cover only the projects the caller may read.
func TestProjectTags(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := newProjectService(t, rowreads.WithRepo(repo), nil)
	svc.deps.Orgs = f.Membership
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

	// A viewer and an outsider set nothing (an org admin may:
	// TestProjectTagsOrgAdmin).
	for _, ctx := range []context.Context{f.Viewer, f.Outsider} {
		_, err := set(ctx, f.ProjectID, "team:web")
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	}
	_, err = set(f.Owner, f.ProjectID, "mobile")
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a tag is key:value")

	// A private project of the owner's, tagged: the owner counts it, nobody
	// else does.
	org := viewertest.OrgID
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(context.Background(), &db.Project{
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

// An owner or admin of the project's org may set the tags of a project shared
// with the org, as a person; a project its owner keeps private stays theirs
// alone, and a plain member of the org sets none.
func TestProjectTagsOrgAdmin(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := newProjectService(t, rowreads.WithRepo(repo), nil)
	svc.deps.Orgs = f.Membership
	set := func(ctx context.Context, id string, tags ...string) error {
		_, err := svc.SetProjectTags(ctx, connect.NewRequest(&reliantv1.SetProjectTagsRequest{ProjectId: id, Tags: tags}))
		return err
	}
	tagsOf := func(id string) []string {
		t.Helper()
		resp, err := svc.GetProject(f.Owner, connect.NewRequest(&reliantv1.GetProjectRequest{ProjectId: id}))
		require.NoError(t, err)
		return resp.Msg.Project.GetTags()
	}

	// The fixture's project is shared with the org: its admin tags it.
	require.NoError(t, set(f.Admin, f.ProjectID, "team:mobile"))
	assert.Equal(t, []string{"team:mobile"}, tagsOf(f.ProjectID))

	// A plain member of the org does not, and nor does the admin through an
	// agent's CLI login: administering is a person's act.
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(set(f.Viewer, f.ProjectID, "team:web")))
	asAgent := f.ContextAs(f.AdminID, auth.CredentialAccessToken)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(set(asAgent, f.ProjectID, "team:web")))
	assert.Equal(t, []string{"team:mobile"}, tagsOf(f.ProjectID), "a refused set changes nothing")

	// A project in the same org that its owner has not shared stays the
	// owner's alone: the admin cannot tag it.
	org := viewertest.OrgID
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(context.Background(), &db.Project{
		ID: "unshared-" + f.OwnerID, UserID: f.OwnerID, OrgID: &org, Name: "Unshared", Path: "/u",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(set(f.Admin, "unshared-"+f.OwnerID, "team:mobile")))
	assert.Empty(t, tagsOf("unshared-"+f.OwnerID))
	require.NoError(t, set(f.Owner, "unshared-"+f.OwnerID, "team:mobile"), "its owner still may")
}

// interleavedTagWriter commits a project change after the handler authorized its
// snapshot, but before the real store evaluates the write predicate.
type interleavedTagWriter struct {
	ProjectTagWriter
	before func()
}

func (w interleavedTagWriter) SetProjectTagsIfAuthorized(ctx context.Context, p *core.Project, tags []string) error {
	w.before()
	return w.ProjectTagWriter.SetProjectTagsIfAuthorized(ctx, p, tags)
}

func TestProjectTagsRejectChangedAuthorization(t *testing.T) {
	for _, change := range []struct {
		name string
		sql  string
	}{
		{"unshare", "visibility = NULL, shared_at = NULL"},
		{"move org", "org_id = 'another-org'"},
		{"change owner", "user_id = 'another-owner'"},
		{"delete", "delete_after = NOW()"},
	} {
		t.Run(change.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			f := viewertest.New(t, repo)
			svc := newProjectService(t, rowreads.WithRepo(repo), nil)
			svc.deps.Orgs = f.Membership
			_, err := svc.SetProjectTags(f.Owner, connect.NewRequest(&reliantv1.SetProjectTagsRequest{
				ProjectId: f.ProjectID, Tags: []string{"team:original"},
			}))
			require.NoError(t, err)
			svc.deps.Tags = interleavedTagWriter{ProjectTagWriter: svc.deps.Tags, before: func() {
				_, err := repo.ORM().Bun().NewRaw("UPDATE projects SET "+change.sql+" WHERE id = ?", f.ProjectID).Exec(context.Background())
				require.NoError(t, err)
			}}
			_, err = svc.SetProjectTags(f.Admin, connect.NewRequest(&reliantv1.SetProjectTagsRequest{
				ProjectId: f.ProjectID, Tags: []string{"team:unauthorized"},
			}))
			require.Equal(t, connect.CodeNotFound, svcerr.Code(err))
			var row struct {
				Tags []string `bun:"tags,array"`
			}
			require.NoError(t, repo.ORM().Bun().NewRaw("SELECT tags FROM projects WHERE id = ?", f.ProjectID).Scan(context.Background(), &row))
			assert.Equal(t, []string{"team:original"}, row.Tags)
		})
	}
}
