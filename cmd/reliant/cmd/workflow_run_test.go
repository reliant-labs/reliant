// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/errreason"
)

type fakeRunChatService struct {
	reliantv1connect.UnimplementedChatServiceHandler
	got *reliantv1.StartChatRequest
}

func (f *fakeRunChatService) StartChat(_ context.Context, r *connect.Request[reliantv1.StartChatRequest]) (*connect.Response[reliantv1.StartChatResponse], error) {
	f.got = r.Msg
	return connect.NewResponse(&reliantv1.StartChatResponse{
		Chat: &reliantv1.Chat{Id: "chat-1", Title: r.Msg.GetTitle()},
	}), nil
}

// runWorkflowRunCmd runs `reliant workflow run` against a fake ChatService and
// returns the StartChat request it sent and what it printed.
func runWorkflowRunCmd(t *testing.T, args ...string) (*reliantv1.StartChatRequest, string) {
	t.Helper()
	got, out, err := execWorkflowRunCmd(t, nil, append([]string{"--project-id", "p1"}, args...)...)
	require.NoError(t, err)
	require.NotNil(t, got, "StartChat was called")
	return got, out
}

// execWorkflowRunCmd runs `reliant workflow run` with args against a fake
// ChatService plus whatever other fakes register mounts. It returns the
// StartChat request (nil when none was sent), the output and the error.
func execWorkflowRunCmd(t *testing.T, register func(*http.ServeMux), args ...string) (*reliantv1.StartChatRequest, string, error) {
	t.Helper()
	isolateForgeCredHome(t)
	fake := &fakeRunChatService{}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewChatServiceHandler(fake))
	if register != nil {
		register(mux)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_test")

	cmd := newWorkflowRunCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return fake.got, out.String(), err
}

type fakeRunDaemons struct {
	reliantv1connect.UnimplementedDaemonRegistryServiceHandler
}

func (fakeRunDaemons) ListDaemons(context.Context, *connect.Request[reliantv1.ListDaemonsRequest]) (*connect.Response[reliantv1.ListDaemonsResponse], error) {
	return connect.NewResponse(&reliantv1.ListDaemonsResponse{Daemons: []*reliantv1.DaemonInfo{
		{DaemonId: "d-laptop", Hostname: "laptop"},
		{DaemonId: "d-cloud", Hostname: "cloud"},
	}}), nil
}

type fakeRunProjects struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	rows []*reliantv1.ProjectDaemon
}

func (f fakeRunProjects) ListProjectDaemons(context.Context, *connect.Request[reliantv1.ListProjectDaemonsRequest]) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProjectDaemonsResponse{ProjectDaemons: f.rows}), nil
}

// --project-id wins over --project-path, so nothing looks the project up on
// the --daemon machine: the run is refused before StartChat unless the
// project is checked out there, and sent to that machine when it is.
func TestWorkflowRun_ProjectIDWithDaemonNeedsTheProjectOnThatMachine(t *testing.T) {
	installed := reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED
	installing := reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLING
	mounts := func(rows ...*reliantv1.ProjectDaemon) func(*http.ServeMux) {
		return func(mux *http.ServeMux) {
			mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(fakeRunDaemons{}))
			mux.Handle(reliantv1connect.NewProjectServiceHandler(fakeRunProjects{rows: rows}))
		}
	}

	t.Run("on that machine", func(t *testing.T) {
		got, _, err := execWorkflowRunCmd(t, mounts(
			&reliantv1.ProjectDaemon{ProjectId: "p1", DaemonId: "d-cloud", InstallState: installed},
		), "--project-id", "p1", "--daemon", "cloud", "cicd-probe")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "d-cloud", got.GetDaemonId())
	})

	t.Run("only on another machine", func(t *testing.T) {
		got, _, err := execWorkflowRunCmd(t, mounts(
			&reliantv1.ProjectDaemon{ProjectId: "p1", DaemonId: "d-laptop", InstallState: installed},
			&reliantv1.ProjectDaemon{ProjectId: "p2", DaemonId: "d-cloud", InstallState: installed},
		), "--project-id", "p1", "--daemon", "cloud", "cicd-probe")
		require.ErrorContains(t, err, "project p1 is not on machine d-cloud")
		assert.ErrorContains(t, err, "--project-path")
		assert.Nil(t, got, "no run is started")
	})

	t.Run("still installing there", func(t *testing.T) {
		got, _, err := execWorkflowRunCmd(t, mounts(
			&reliantv1.ProjectDaemon{ProjectId: "p1", DaemonId: "d-cloud", InstallState: installing},
		), "--project-id", "p1", "--daemon", "cloud", "cicd-probe")
		require.ErrorContains(t, err, "not ready on machine d-cloud")
		assert.Nil(t, got)
	})

	t.Run("--project-path is ignored when --project-id is given", func(t *testing.T) {
		got, _, err := execWorkflowRunCmd(t, mounts(),
			"--project-id", "p1", "--project-path", t.TempDir(), "--daemon", "cloud", "cicd-probe")
		require.ErrorContains(t, err, "project p1 is not on machine d-cloud")
		assert.Nil(t, got)
	})
}

// A command-line run is recorded as cli.run, which keeps it out of the
// sidebar, and the server titles it from the workflow and the message.
func TestWorkflowRun_StartsACLIRun(t *testing.T) {
	req, out := runWorkflowRunCmd(t, "cicd-probe", "-m", "inventory the machine")
	assert.True(t, req.GetCliRun())
	assert.Nil(t, req.Title, "the server titles it from the message")
	assert.Equal(t, "inventory the machine", req.GetMessages()[0].GetContent())
	assert.Contains(t, out, "chat-1")
}

// With no message the CLI sends a kick message, which names no subject, so
// the title is the workflow and the start time rather than the kick message.
func TestWorkflowRun_TitlesAMessagelessRunByWorkflowAndTime(t *testing.T) {
	req, out := runWorkflowRunCmd(t, "cicd-probe")
	require.NotNil(t, req.Title)
	assert.True(t, strings.HasPrefix(req.GetTitle(), "cicd-probe · "), req.GetTitle())
	assert.NotContains(t, req.GetTitle(), "Run the")
	assert.Contains(t, out, "listed under Runs")
}

// Bug 5b73a559: the server never reads text as a boolean or number, so
// `--input asap=true` must reach it as a boolean (it used to be the text
// "true", which a boolean input refuses). Text that a number would lose stays
// text, and a quoted value is always text.
func TestWorkflowRun_InputsKeepTheirType(t *testing.T) {
	req, _ := runWorkflowRunCmd(t, "release-forge",
		"--input", "asap=true", "--input", "every=10", "--input", "version=1.10",
		"--input", `sha="0123"`, "--input", "ref=main")
	params := req.GetWorkflowParams()
	assert.Equal(t, true, params["asap"].AsInterface())
	assert.Equal(t, float64(10), params["every"].AsInterface())
	assert.Equal(t, "1.10", params["version"].AsInterface())
	assert.Equal(t, "0123", params["sha"].AsInterface())
	assert.Equal(t, "main", params["ref"].AsInterface())
}

type fakeRunWorkflows struct {
	reliantv1connect.UnimplementedWorkflowServiceHandler
	got *reliantv1.GetWorkflowRequest
	wf  *reliantv1.Workflow
}

func (f *fakeRunWorkflows) GetWorkflow(_ context.Context, r *connect.Request[reliantv1.GetWorkflowRequest]) (*connect.Response[reliantv1.GetWorkflowResponse], error) {
	f.got = r.Msg
	return connect.NewResponse(&reliantv1.GetWorkflowResponse{Workflow: f.wf}), nil
}

// Bug 4b5ed947: `--input test_command=false` sent a boolean to a string input,
// which the run refused ("expects string, got bool"). Each value is now read
// as the type the workflow declares for it, which the CLI asks the server.
func TestWorkflowRun_InputsAreReadAsTheirDeclaredType(t *testing.T) {
	text := func() *reliantv1.Input {
		return &reliantv1.Input{Type: "string", Config: &reliantv1.Input_StringInput{StringInput: &reliantv1.StringInputConfig{}}}
	}
	workflows := &fakeRunWorkflows{wf: &reliantv1.Workflow{Name: "run-tests", Inputs: map[string]*reliantv1.Input{
		"test_command": text(),
		"version":      text(),
		"sha":          text(),
		"unattended":   {Type: "boolean", Config: &reliantv1.Input_BooleanInput{BooleanInput: &reliantv1.BooleanInputConfig{}}},
		"attempts":     {Type: "integer", Config: &reliantv1.Input_IntegerInput{IntegerInput: &reliantv1.IntegerInputConfig{}}},
		"ratio":        {Type: "number", Config: &reliantv1.Input_NumberInput{NumberInput: &reliantv1.NumberInputConfig{}}},
		"skills":       {Type: "array", Config: &reliantv1.Input_ArrayInput{ArrayInput: &reliantv1.ArrayInputConfig{}}},
	}}}
	got, _, err := execWorkflowRunCmd(t, func(mux *http.ServeMux) {
		mux.Handle(reliantv1connect.NewWorkflowServiceHandler(workflows))
	}, "--project-id", "p1", "run-tests",
		"-i", "test_command=false", "-i", "version=10", "-i", `sha="0123"`,
		"-i", "unattended=false", "-i", "attempts=3", "-i", "ratio=1e3",
		"-i", `skills=["forge/forge"]`, "-i", "undeclared=true")
	require.NoError(t, err)
	assert.Equal(t, "p1", workflows.got.GetProjectId())
	assert.Equal(t, "run-tests", workflows.got.GetName())
	params := got.GetWorkflowParams()
	assert.Equal(t, "false", params["test_command"].AsInterface(), "a string input keeps the text")
	assert.Equal(t, "10", params["version"].AsInterface())
	assert.Equal(t, "0123", params["sha"].AsInterface(), "a quoted value is still unquoted")
	assert.Equal(t, false, params["unattended"].AsInterface())
	assert.Equal(t, float64(3), params["attempts"].AsInterface())
	assert.Equal(t, float64(1000), params["ratio"].AsInterface(), "a number input reads 1e3 as a number")
	assert.Equal(t, []interface{}{"forge/forge"}, params["skills"].AsInterface())
	assert.Equal(t, true, params["undeclared"].AsInterface(), "an undeclared input is read as before")
}

// A builtin's inputs are read from this binary when the server cannot say (an
// older server without the lookup, here no WorkflowService at all).
func TestWorkflowRun_BuiltinInputTypesWithoutTheServer(t *testing.T) {
	req, _ := runWorkflowRunCmd(t, "agent", "-i", "system_prompt=false", "-i", "max_turns=5")
	assert.Equal(t, "builtin://agent", req.GetWorkflow())
	assert.Equal(t, "false", req.GetWorkflowParams()["system_prompt"].AsInterface())
	assert.Equal(t, float64(5), req.GetWorkflowParams()["max_turns"].AsInterface())
}

func TestWorkflowRun_KeepsAnExplicitTitle(t *testing.T) {
	req, _ := runWorkflowRunCmd(t, "cicd-probe", "--title", "probe: kube access")
	assert.Equal(t, "probe: kube access", req.GetTitle())
}

// knownProjects is a server on which every folder already belongs to a
// project: CreateProject refuses it with err.
type knownProjects struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	err  error
	list []*reliantv1.Project
}

func (k knownProjects) CreateProject(context.Context, *connect.Request[reliantv1.CreateProjectRequest]) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	return nil, svcerr.ToConnect(k.err)
}

func (k knownProjects) ListProjects(context.Context, *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProjectsResponse{Projects: k.list}), nil
}

// `workflow run --project-path` in a second checkout of a project the machine
// has elsewhere runs in the workspace that folder is, and never quietly in the
// project's main checkout.
func TestWorkflowRunProjectPathInAnotherCheckout(t *testing.T) {
	folder := t.TempDir()
	legacy := svcerr.WithMetadata(
		svcerr.WithReason(svcerr.AlreadyExists("it is on box at /code/app"), errreason.ProjectCheckedOutElsewhere),
		errreason.ExistingProjectIDHeader, "p-app")
	elsewhere := svcerr.WithMetadata(legacy, errreason.ResolvedDaemonIDHeader, "box")
	main := &reliantv1.Worktree{Id: "w-main", Name: "main", IsMain: true, Path: "/code/app"}
	run := func(t *testing.T, projects knownProjects, worktrees ...*reliantv1.Worktree) (*reliantv1.StartChatRequest, string, *workspacePages, error) {
		workspaces := &workspacePages{pages: [][]*reliantv1.Worktree{{main}, worktrees}}
		got, out, err := execWorkflowRunCmd(t, func(mux *http.ServeMux) {
			mux.Handle(reliantv1connect.NewProjectServiceHandler(projects))
			mux.Handle(reliantv1connect.NewWorktreeServiceHandler(workspaces))
		}, "builtin://agent", "--project-path", folder, "-m", "hi")
		return got, out, workspaces, err
	}

	t.Run("a workspace runs there", func(t *testing.T) {
		got, out, workspaces, err := run(t, knownProjects{err: elsewhere},
			&reliantv1.Worktree{Id: "w-wrong-machine", Path: folder, DaemonId: proto.String("other-box")},
			&reliantv1.Worktree{Id: "w-unknown-machine", Path: folder},
			&reliantv1.Worktree{Id: "w-feat", Name: "fix-login", Path: folder + string(filepath.Separator), DaemonId: proto.String("box")})
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "p-app", got.GetProjectId())
		assert.Equal(t, "w-feat", got.GetWorktreeId())
		assert.Contains(t, out, "fix-login (w-feat)")
		assert.Equal(t, []string{"p-app", "p-app"}, workspaces.listedIn, "both pages of that project's workspaces")
	})

	t.Run("an older server without a machine cannot select a workspace", func(t *testing.T) {
		got, _, workspaces, err := run(t, knownProjects{err: legacy},
			&reliantv1.Worktree{Id: "w-wrong-machine", Path: folder, DaemonId: proto.String("other-box")})
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Empty(t, workspaces.listedIn)
		assert.ErrorContains(t, err, "retry with --daemon")
	})

	t.Run("any other checkout is refused and names the project", func(t *testing.T) {
		got, _, _, err := run(t, knownProjects{err: elsewhere}, &reliantv1.Worktree{Id: "w-feat", Name: "fix-login", Path: "/wt/other", DaemonId: proto.String("box")})
		require.Error(t, err)
		assert.Nil(t, got, "nothing started")
		assert.ErrorContains(t, err, "no workspace of the project is at this folder")
		assert.ErrorContains(t, err, "--project-id p-app")
	})

	t.Run("the project's own checkout runs in no workspace", func(t *testing.T) {
		got, _, workspaces, err := run(t, knownProjects{err: svcerr.WithMetadata(
			svcerr.AlreadyExists("a project already exists at this path"), errreason.ExistingProjectIDHeader, "p-app")})
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "p-app", got.GetProjectId())
		assert.Nil(t, got.WorktreeId)
		assert.Empty(t, workspaces.listedIn)
	})

	t.Run("a server that does not name the project is asked by path", func(t *testing.T) {
		older := svcerr.AlreadyExists("a project already exists for this folder")
		got, _, _, err := run(t, knownProjects{err: older, list: []*reliantv1.Project{{Id: "p-app", Path: folder}}})
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "p-app", got.GetProjectId())

		_, _, _, err = run(t, knownProjects{err: older, list: []*reliantv1.Project{{Id: "p-app", Path: "/code/app"}}})
		assert.ErrorContains(t, err, "pass --project-id")
	})
}

// workspacePages serves a project's workspaces, a page at a time.
type workspacePages struct {
	reliantv1connect.UnimplementedWorktreeServiceHandler
	pages    [][]*reliantv1.Worktree
	listedIn []string
}

func (f *workspacePages) ListWorktrees(_ context.Context, req *connect.Request[reliantv1.ListWorktreesRequest]) (*connect.Response[reliantv1.ListWorktreesResponse], error) {
	f.listedIn = append(f.listedIn, req.Msg.GetProjectId())
	page := 0
	if req.Msg.GetPageToken() == "p2" {
		page = 1
	}
	resp := &reliantv1.ListWorktreesResponse{Worktrees: f.pages[page]}
	if page+1 < len(f.pages) {
		resp.NextPageToken = "p2"
	}
	return connect.NewResponse(resp), nil
}
