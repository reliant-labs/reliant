// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// folderProjects serves projects, a page at a time, and where they are checked
// out.
type folderProjects struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	projects  []*reliantv1.Project
	checkouts []*reliantv1.ProjectDaemon
	deleted   []string
}

func (f *folderProjects) ListProjects(_ context.Context, r *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	limit := int(r.Msg.GetLimit())
	if limit <= 0 {
		limit = 100
	}
	from := min(int(r.Msg.GetOffset()), len(f.projects))
	to := min(from+limit, len(f.projects))
	return connect.NewResponse(&reliantv1.ListProjectsResponse{Projects: f.projects[from:to]}), nil
}

func (f *folderProjects) ListProjectDaemons(context.Context, *connect.Request[reliantv1.ListProjectDaemonsRequest]) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProjectDaemonsResponse{ProjectDaemons: f.checkouts}), nil
}

func (f *folderProjects) DeleteProject(_ context.Context, r *connect.Request[reliantv1.DeleteProjectRequest]) (*connect.Response[reliantv1.DeleteProjectResponse], error) {
	f.deleted = append(f.deleted, r.Msg.GetProjectId())
	return connect.NewResponse(&reliantv1.DeleteProjectResponse{}), nil
}

// folderCLI points the CLI at a server holding projects, and returns the
// folder the test runs in.
func folderCLI(t *testing.T, projects *folderProjects) (*fakeWorkspaces, *triggerListFilter, string) {
	t.Helper()
	cliconntest.Isolate(t)
	t.Setenv(daemonpolicy.AgentShellEnv, "")
	require.NoError(t, os.Unsetenv(daemonpolicy.AgentShellEnv))
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	workspaces := &fakeWorkspaces{pages: [][]*reliantv1.Worktree{{}}}
	triggers := &triggerListFilter{}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewProjectServiceHandler(projects))
	mux.Handle(reliantv1connect.NewWorktreeServiceHandler(workspaces))
	mux.Handle(reliantv1connect.NewTriggerServiceHandler(triggers))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Chdir(dir)
	return workspaces, triggers, dir
}

// thisComputerIs records id as a daemon of this computer.
func thisComputerIs(t *testing.T, id string) {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	data := filepath.Join(home, ".reliant", "instances", "origin", "account", "workspace")
	require.NoError(t, os.MkdirAll(data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "daemon-id"), []byte(id+"\n"), 0o600))
}

func checkout(project, machine, path string) *reliantv1.ProjectDaemon {
	return &reliantv1.ProjectDaemon{
		ProjectId: project, DaemonId: machine, Path: path,
		InstallState: reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED,
	}
}

// A project checked out on this computer at another path than the one it was
// created at is the project of that folder, from anywhere under it.
func TestProjectOfFolder_ACheckoutAtAnotherPath(t *testing.T) {
	projects := &folderProjects{projects: []*reliantv1.Project{{Id: "p-shop", Name: "shop", Path: "/Users/owner/shop"}}}
	workspaces, triggers, dir := folderCLI(t, projects)
	projects.checkouts = []*reliantv1.ProjectDaemon{checkout("p-shop", "here", dir)}

	out, err := executeIn(t, "", "trigger", "list")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"p-shop"}, triggers.projects)

	sub := filepath.Join(dir, "src")
	require.NoError(t, os.Mkdir(sub, 0o755))
	t.Chdir(sub)
	out, err = executeIn(t, "", "worktree", "list")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"p-shop"}, workspaces.listedIn)

	out, err = executeIn(t, "", "worktree", "list", "--project", dir)
	require.NoError(t, err, out)
	assert.Equal(t, []string{"p-shop", "p-shop"}, workspaces.listedIn)
}

// Two projects that fit one folder equally are refused, naming both.
func TestProjectOfFolder_TwoProjectsAtOnePathAreRefused(t *testing.T) {
	projects := &folderProjects{projects: []*reliantv1.Project{
		{Id: "p-one", Name: "one", Path: "/elsewhere/one"},
		{Id: "p-two", Name: "two", Path: "/elsewhere/two"},
	}}
	workspaces, triggers, dir := folderCLI(t, projects)
	projects.checkouts = []*reliantv1.ProjectDaemon{checkout("p-one", "a", dir), checkout("p-two", "b", dir)}

	for _, args := range [][]string{{"worktree", "list"}, {"trigger", "list"}} {
		out, err := executeIn(t, "", args...)
		require.Error(t, err, "%v: %s", args, out)
		assert.ErrorContains(t, err, "p-one", "%v", args)
		assert.ErrorContains(t, err, "p-two", "%v", args)
	}
	assert.Empty(t, workspaces.listedIn)
	assert.Empty(t, triggers.projects)
}

// This computer's checkout beats another machine's, which beats a project's
// own path; a deeper folder beats all three.
func TestProjectOfFolder_Precedence(t *testing.T) {
	projects := &folderProjects{}
	workspaces, _, dir := folderCLI(t, projects)
	deeper := filepath.Join(dir, "nested")
	require.NoError(t, os.Mkdir(deeper, 0o755))
	list := func() string {
		workspaces.listedIn = nil
		out, err := executeIn(t, "", "worktree", "list")
		require.NoError(t, err, out)
		require.Len(t, workspaces.listedIn, 1)
		return workspaces.listedIn[0]
	}
	projects.projects = []*reliantv1.Project{
		{Id: "p-path", Name: "path", Path: dir},
		{Id: "p-other", Name: "other", Path: "/elsewhere/other"},
		{Id: "p-here", Name: "here", Path: "/elsewhere/here"},
		{Id: "p-nested", Name: "nested", Path: deeper},
	}

	projects.checkouts = []*reliantv1.ProjectDaemon{checkout("p-other", "other-machine", dir)}
	assert.Equal(t, "p-other", list(), "a checkout beats a project path")

	thisComputerIs(t, "this-machine")
	projects.checkouts = append(projects.checkouts, checkout("p-here", "this-machine", dir))
	assert.Equal(t, "p-here", list(), "this computer's checkout beats another machine's")

	t.Chdir(deeper)
	assert.Equal(t, "p-nested", list(), "the deepest folder wins first")
}

// A clone that has not landed is not a folder of the project yet.
func TestProjectOfFolder_AnUnfinishedCloneDoesNotCount(t *testing.T) {
	projects := &folderProjects{projects: []*reliantv1.Project{{Id: "p-shop", Name: "shop", Path: "/elsewhere"}}}
	_, _, dir := folderCLI(t, projects)
	row := checkout("p-shop", "here", dir)
	row.InstallState = reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLING
	projects.checkouts = []*reliantv1.ProjectDaemon{row}

	out, err := executeIn(t, "", "worktree", "list")
	require.Error(t, err, out)
	assert.ErrorContains(t, err, "no project of yours holds")
}

// The server answers 100 projects a page; the folder's may be on a later one.
func TestProjectOfFolder_ReadsEveryPage(t *testing.T) {
	projects := &folderProjects{}
	workspaces, _, dir := folderCLI(t, projects)
	for i := range 100 {
		projects.projects = append(projects.projects, &reliantv1.Project{Id: fmt.Sprintf("p-%d", i), Path: fmt.Sprintf("/elsewhere/%d", i)})
	}
	projects.projects = append(projects.projects, &reliantv1.Project{Id: "p-last", Path: dir})

	out, err := executeIn(t, "", "worktree", "list")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"p-last"}, workspaces.listedIn)
}

// `project delete .` takes a checkout's word only from this computer: another
// machine's folder at the same path can be something else.
func TestProjectDeleteByFolder_OnlyThisComputersCheckouts(t *testing.T) {
	projects := &folderProjects{projects: []*reliantv1.Project{{Id: "p-shop", Name: "shop", Path: "/elsewhere"}}}
	_, _, dir := folderCLI(t, projects)
	projects.checkouts = []*reliantv1.ProjectDaemon{checkout("p-shop", "other-machine", dir)}

	out, err := executeIn(t, "", "project", "delete", ".", "--yes")
	require.Error(t, err, out)
	assert.Empty(t, projects.deleted)

	thisComputerIs(t, "this-machine")
	projects.checkouts = []*reliantv1.ProjectDaemon{checkout("p-shop", "this-machine", dir)}
	out, err = executeIn(t, "", "project", "delete", ".", "--yes")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"p-shop"}, projects.deleted)
}

// `delete --now` cannot be undone: a folder that is both a live checkout here
// and a deleted project's is refused, not guessed at.
func TestProjectPurgeByFolder_ADeletedProjectAtTheFolderIsRefused(t *testing.T) {
	cliconntest.Isolate(t)
	thisComputerIs(t, "this-machine")
	dir := t.TempDir()
	client := &purgeFolderClient{
		fakeDeleteClient: &fakeDeleteClient{
			projects: []*reliantv1.Project{{Id: "p-live", Name: "live", Path: "/elsewhere"}},
			// A server with a restore window: it lists what was deleted.
			deleteAfter: "2027-01-09T10:00:00Z",
			scheduled:   []*reliantv1.Project{{Id: "p-gone", Name: "gone", Path: dir}},
		},
		checkouts: []*reliantv1.ProjectDaemon{checkout("p-live", "this-machine", dir)},
	}

	_, err := findProjectRefToPurge(context.Background(), client, dir)
	require.Error(t, err)
	assert.ErrorContains(t, err, "p-live")
	assert.ErrorContains(t, err, "p-gone")
}

// purgeFolderClient is fakeDeleteClient with checkouts.
type purgeFolderClient struct {
	*fakeDeleteClient
	checkouts []*reliantv1.ProjectDaemon
}

func (c *purgeFolderClient) ListProjectDaemons(context.Context, *connect.Request[reliantv1.ListProjectDaemonsRequest]) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProjectDaemonsResponse{ProjectDaemons: c.checkouts}), nil
}
