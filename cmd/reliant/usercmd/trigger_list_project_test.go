package usercmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// triggerListProjects is a project service holding one project, that counts
// creates.
type triggerListProjects struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	mu      sync.Mutex
	project *reliantv1.Project
	creates int
}

func (p *triggerListProjects) ListProjects(context.Context, *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProjectsResponse{Projects: []*reliantv1.Project{p.project}}), nil
}

func (p *triggerListProjects) CreateProject(context.Context, *connect.Request[reliantv1.CreateProjectRequest]) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creates++
	return connect.NewResponse(&reliantv1.CreateProjectResponse{Project: &reliantv1.Project{Id: "created"}}), nil
}

// triggerListFilter records the project each trigger list asked for.
type triggerListFilter struct {
	reliantv1connect.UnimplementedTriggerServiceHandler
	mu       sync.Mutex
	projects []string
}

func (f *triggerListFilter) ListTriggers(_ context.Context, r *connect.Request[reliantv1.ListTriggersRequest]) (*connect.Response[reliantv1.ListTriggersResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects = append(f.projects, r.Msg.GetProjectId())
	return connect.NewResponse(&reliantv1.ListTriggersResponse{}), nil
}

// `reliant trigger list` in a folder lists that folder's project's triggers
// when it is a project, and everyone's when it is not, and never makes it a
// project: an agent listing triggers from its scratch directory made the
// directory a project in the owner's account (2026-12-15).
func TestTriggerList_FindsTheFoldersProjectNeverCreatesOne(t *testing.T) {
	cliconntest.Isolate(t)
	root := t.TempDir()
	repoDir, scratch := filepath.Join(root, "repo"), filepath.Join(root, "scratch")
	for _, d := range []string{repoDir, scratch} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	projects := &triggerListProjects{project: &reliantv1.Project{Id: "project-repo", Path: repoDir}}
	triggers := &triggerListFilter{}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewProjectServiceHandler(projects))
	mux.Handle(reliantv1connect.NewTriggerServiceHandler(triggers))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)

	t.Chdir(scratch)
	_, stderr, err := execute(t, "trigger", "list")
	require.NoError(t, err, stderr)
	t.Chdir(repoDir)
	_, stderr, err = execute(t, "trigger", "list")
	require.NoError(t, err, stderr)

	assert.Zero(t, projects.creates, "listing triggers created a project")
	assert.Equal(t, []string{"", "project-repo"}, triggers.projects,
		"a folder that is no project lists every trigger; a project's folder lists its own")
}
