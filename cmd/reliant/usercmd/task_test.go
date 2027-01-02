// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

var updateTaskGolden = flag.Bool("update-task-golden", false,
	"rewrite testdata/task/*.golden from the current output")

// checkTaskGolden compares got with testdata/task/<name>.
// Regenerate with: go test ./cmd/reliant/usercmd -run TestTask -update-task-golden
func checkTaskGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "task", name)
	if *updateTaskGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "regenerate with -update-task-golden")
	assert.Equal(t, string(want), got, "%s differs (regenerate with -update-task-golden)", path)
}

// hostile is what someone else could put in a task: a screen clear, an OSC
// clipboard write, a one-byte CSI, a bidirectional override and a carriage
// return that would overwrite the line.
const hostile = "\x1b[2J\x1b]52;c;ZXZpbA==\x07\u009b31m\u202e\rX"

var taskTime = timestamppb.New(time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC))

// fakeWork is a WorkService with one organization and two tasks. err, set by a
// test, answers every write.
type fakeWork struct {
	reliantv1connect.UnimplementedWorkServiceHandler

	access *reliantv1.GetWorkAccessResponse
	err    error

	listed  *reliantv1.ListWorkTasksRequest
	created *reliantv1.CreateWorkTaskRequest
	updates []*reliantv1.UpdateWorkTaskRequest
	moved   *reliantv1.MoveWorkTaskRequest
	linked  *reliantv1.AddWorkLinkRequest
	waited  *reliantv1.AddWorkWaitRequest
	comment string
}

func newFakeWork() *fakeWork {
	return &fakeWork{access: &reliantv1.GetWorkAccessResponse{Enabled: true, OrgId: "org-acme", UserId: "user-me", AppUrl: "https://app.example.test"}}
}

func answer[T any](msg *T) (*connect.Response[T], error) { return connect.NewResponse(msg), nil }

func (f *fakeWork) GetWorkAccess(context.Context, *connect.Request[reliantv1.GetWorkAccessRequest]) (*connect.Response[reliantv1.GetWorkAccessResponse], error) {
	return answer(f.access)
}

func (f *fakeWork) ListWorkLanes(context.Context, *connect.Request[reliantv1.ListWorkLanesRequest]) (*connect.Response[reliantv1.ListWorkLanesResponse], error) {
	return answer(&reliantv1.ListWorkLanesResponse{Lanes: []*reliantv1.WorkLane{
		{Id: "lane-triage", Name: "Triage", Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE},
		{Id: "lane-ready", Name: "Ready", Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_READY},
		{Id: "lane-building", Name: "Building", Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_IN_PROGRESS},
	}})
}

func (f *fakeWork) ListWorkTags(context.Context, *connect.Request[reliantv1.ListWorkTagsRequest]) (*connect.Response[reliantv1.ListWorkTagsResponse], error) {
	return answer(&reliantv1.ListWorkTagsResponse{Tags: []*reliantv1.WorkTag{
		{Id: "tag-area", Name: "area"}, {Id: "tag-billing", Name: "billing", ParentTagId: "tag-area"},
	}})
}

var fakeGoal = &reliantv1.WorkGoal{
	Id: "goal-1", Title: "Launch billing" + hostile, OwnerUserId: "user-me", DueOn: "2027-03-31",
	TasksDone: 1, TasksTotal: 3, Version: 2, CreatedAt: taskTime,
	CreatedBy: &reliantv1.WorkAuthor{Kind: reliantv1.WorkActorKind_WORK_ACTOR_KIND_PERSON, UserId: "user-me"},
}

func (f *fakeWork) ListWorkGoals(context.Context, *connect.Request[reliantv1.ListWorkGoalsRequest]) (*connect.Response[reliantv1.ListWorkGoalsResponse], error) {
	return answer(&reliantv1.ListWorkGoalsResponse{Goals: []*reliantv1.WorkGoal{fakeGoal}})
}

func (f *fakeWork) GetWorkGoal(context.Context, *connect.Request[reliantv1.GetWorkGoalRequest]) (*connect.Response[reliantv1.GetWorkGoalResponse], error) {
	return answer(&reliantv1.GetWorkGoalResponse{Goal: fakeGoal})
}

// fakeTask is T-12, in Triage and waiting; T-9 is any other number.
func fakeTask(number int64) *reliantv1.WorkTask {
	if number != 12 {
		return &reliantv1.WorkTask{Id: "task-9", Number: number, Title: "Other", LaneId: "lane-ready", Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_READY, Version: 1}
	}
	return &reliantv1.WorkTask{
		Id: "task-12", Number: 12, Version: 4,
		Title:       "Export invoices" + hostile,
		Description: "One file per month.\nLane: Done" + hostile,
		DoneWhen:    "The export matches the invoice page",
		LaneId:      "lane-triage", Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE,
		Priority: reliantv1.WorkPriority_WORK_PRIORITY_HIGH, GoalId: "goal-1", TagIds: []string{"tag-billing"},
		Assignee:  &reliantv1.WorkAssignee{Kind: reliantv1.WorkAssigneeKind_WORK_ASSIGNEE_KIND_PERSON, Id: "user-me"},
		Projects:  []*reliantv1.WorkProjectRef{{ProjectId: "proj-1"}, {Private: true}},
		CreatedAt: taskTime, UpdatedAt: taskTime,
		CreatedBy: &reliantv1.WorkAuthor{Kind: reliantv1.WorkActorKind_WORK_ACTOR_KIND_AGENT, UserId: "user-me", WorkflowName: "triage"},
		OpenWaits: []*reliantv1.WorkWait{
			{Id: "wait-person", Kind: reliantv1.WorkWaitKind_WORK_WAIT_KIND_PERSON, Note: "Which currency?" + hostile},
			{Id: "wait-task", Kind: reliantv1.WorkWaitKind_WORK_WAIT_KIND_TASK, OnTask: &reliantv1.WorkTaskRef{Number: 9, Title: "Other"}},
		},
	}
}

func (f *fakeWork) ListWorkTasks(_ context.Context, req *connect.Request[reliantv1.ListWorkTasksRequest]) (*connect.Response[reliantv1.ListWorkTasksResponse], error) {
	f.listed = req.Msg
	return answer(&reliantv1.ListWorkTasksResponse{Tasks: []*reliantv1.WorkTask{fakeTask(12), fakeTask(9)}, TotalCount: 3, NextPageToken: "2"})
}

func (f *fakeWork) GetWorkTask(_ context.Context, req *connect.Request[reliantv1.GetWorkTaskRequest]) (*connect.Response[reliantv1.GetWorkTaskResponse], error) {
	number := req.Msg.GetNumber()
	if req.Msg.GetTaskId() == "task-9" {
		number = 9
	}
	out := &reliantv1.GetWorkTaskResponse{Task: fakeTask(number)}
	if number == 12 {
		out.Links = []*reliantv1.WorkLink{
			{Id: "link-pr", Kind: reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST, Ref: "acme/app#7", Url: "https://github.com/acme/app/pull/7", Status: reliantv1.WorkLinkStatus_WORK_LINK_STATUS_MERGED, Title: "Export" + hostile},
			{Id: "link-task", Kind: reliantv1.WorkLinkKind_WORK_LINK_KIND_TASK, Ref: "task-9"},
			{Id: "link-chat", Kind: reliantv1.WorkLinkKind_WORK_LINK_KIND_CHAT, Private: true},
		}
		out.Claims = []*reliantv1.WorkClaim{{
			Role: "build", HolderKind: reliantv1.WorkClaimHolderKind_WORK_CLAIM_HOLDER_KIND_RUN, UserId: "user-2", WorkflowName: "builder",
			State: reliantv1.WorkClaimState_WORK_CLAIM_STATE_FAILED, Reason: "tests failed" + hostile, CreatedAt: taskTime,
		}}
		out.Comments = []*reliantv1.WorkComment{{Body: "Newest." + hostile, CreatedAt: taskTime, Author: &reliantv1.WorkAuthor{Kind: reliantv1.WorkActorKind_WORK_ACTOR_KIND_PERSON, UserId: "user-2"}}}
		out.CommentCount = 2
	}
	return answer(out)
}

func (f *fakeWork) ListWorkComments(context.Context, *connect.Request[reliantv1.ListWorkCommentsRequest]) (*connect.Response[reliantv1.ListWorkCommentsResponse], error) {
	author := &reliantv1.WorkAuthor{Kind: reliantv1.WorkActorKind_WORK_ACTOR_KIND_PERSON, UserId: "user-2"}
	return answer(&reliantv1.ListWorkCommentsResponse{Comments: []*reliantv1.WorkComment{
		{Body: "Oldest.", CreatedAt: taskTime, Author: author}, {Body: "Newest.", CreatedAt: taskTime, Author: author},
	}, TotalCount: 2})
}

func (f *fakeWork) CreateWorkTask(_ context.Context, req *connect.Request[reliantv1.CreateWorkTaskRequest]) (*connect.Response[reliantv1.CreateWorkTaskResponse], error) {
	f.created = req.Msg
	if f.err != nil {
		return nil, f.err
	}
	return answer(&reliantv1.CreateWorkTaskResponse{Task: &reliantv1.WorkTask{Id: "task-13", Number: 13, Title: req.Msg.GetTitle(), Category: reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE}})
}

func (f *fakeWork) UpdateWorkTask(_ context.Context, req *connect.Request[reliantv1.UpdateWorkTaskRequest]) (*connect.Response[reliantv1.UpdateWorkTaskResponse], error) {
	f.updates = append(f.updates, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	task := fakeTask(12)
	task.Version++
	return answer(&reliantv1.UpdateWorkTaskResponse{Task: task})
}

func (f *fakeWork) MoveWorkTask(_ context.Context, req *connect.Request[reliantv1.MoveWorkTaskRequest]) (*connect.Response[reliantv1.MoveWorkTaskResponse], error) {
	f.moved = req.Msg
	if f.err != nil {
		return nil, f.err
	}
	return answer(&reliantv1.MoveWorkTaskResponse{Task: fakeTask(12)})
}

func (f *fakeWork) AddWorkComment(_ context.Context, req *connect.Request[reliantv1.AddWorkCommentRequest]) (*connect.Response[reliantv1.AddWorkCommentResponse], error) {
	f.comment = req.Msg.GetBody()
	return answer(&reliantv1.AddWorkCommentResponse{Comment: &reliantv1.WorkComment{Id: "c-1", Body: req.Msg.GetBody()}})
}

func (f *fakeWork) AddWorkLink(_ context.Context, req *connect.Request[reliantv1.AddWorkLinkRequest]) (*connect.Response[reliantv1.AddWorkLinkResponse], error) {
	f.linked = req.Msg
	return answer(&reliantv1.AddWorkLinkResponse{Link: &reliantv1.WorkLink{Id: "link-new", Kind: req.Msg.GetKind()}})
}

func (f *fakeWork) AddWorkWait(_ context.Context, req *connect.Request[reliantv1.AddWorkWaitRequest]) (*connect.Response[reliantv1.AddWorkWaitResponse], error) {
	f.waited = req.Msg
	return answer(&reliantv1.AddWorkWaitResponse{Wait: &reliantv1.WorkWait{Id: "wait-new"}})
}

func (f *fakeWork) ClearWorkWait(context.Context, *connect.Request[reliantv1.ClearWorkWaitRequest]) (*connect.Response[reliantv1.ClearWorkWaitResponse], error) {
	if f.err != nil {
		return nil, f.err
	}
	return answer(&reliantv1.ClearWorkWaitResponse{})
}

type fakeTaskProjects struct {
	reliantv1connect.UnimplementedProjectServiceHandler
}

func (fakeTaskProjects) ListProjects(context.Context, *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	return answer(&reliantv1.ListProjectsResponse{Projects: []*reliantv1.Project{{Id: "proj-1", Name: "billing-app"}}})
}

// serveTasks serves mux's handlers and points the commands at it with a stored
// login.
func serveTasks(t *testing.T, path string, handler http.Handler) {
	t.Helper()
	cliconntest.Isolate(t)
	mux := http.NewServeMux()
	if handler != nil {
		mux.Handle(path, handler)
		mux.Handle(reliantv1connect.NewProjectServiceHandler(fakeTaskProjects{}))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
}

func serveFakeWork(t *testing.T, f *fakeWork) {
	t.Helper()
	path, handler := reliantv1connect.NewWorkServiceHandler(f)
	serveTasks(t, path, handler)
}

// noControlCharacters fails when printed output holds a character a terminal
// would act on.
func noControlCharacters(t *testing.T, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			t.Fatalf("output holds %U: %q", r, out)
		}
	}
}

func TestTaskReadsPrintOthersTextSafely(t *testing.T) {
	serveFakeWork(t, newFakeWork())
	for golden, args := range map[string][]string{
		"list.golden":      {"task", "list"},
		"show.golden":      {"task", "show", "T-12"},
		"show_all.golden":  {"task", "show", "12", "--all-comments"},
		"show.json.golden": {"task", "show", "t12", "--json"},
		"lanes.golden":     {"task", "lanes"},
		"tags.golden":      {"task", "tags"},
		"goals.golden":     {"task", "goal", "list"},
		"goal.golden":      {"task", "goal", "show", "goal-1"},
	} {
		t.Run(golden, func(t *testing.T) {
			stdout, stderr, err := execute(t, args...)
			require.NoError(t, err)
			noControlCharacters(t, stdout+stderr)
			checkTaskGolden(t, golden, stdout)
		})
	}

	stdout, stderr, err := execute(t, "task", "list", "--json")
	require.NoError(t, err)
	noControlCharacters(t, stdout)
	assert.Empty(t, stderr)
	var doc struct {
		OrgID string `json:"org_id"`
		Tasks []struct {
			Title string `json:"title"`
		} `json:"tasks"`
		NextPageToken string `json:"next_page_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	require.Len(t, doc.Tasks, 2)
	assert.Equal(t, "org-acme", doc.OrgID)
	assert.Equal(t, "2", doc.NextPageToken)
	assert.Equal(t, fakeTask(12).GetTitle(), doc.Tasks[0].Title, "JSON escapes the text, it does not change it")
}

func TestTaskListFilters(t *testing.T) {
	f := newFakeWork()
	serveFakeWork(t, f)

	_, stderr, err := execute(t, "task", "list")
	require.NoError(t, err)
	assert.Contains(t, stderr, "Organization org-acme: 2 of 3")
	assert.Contains(t, stderr, "--page-token 2")
	assert.Equal(t, openCategories, f.listed.GetCategories(), "done and dropped are left out")

	_, _, err = execute(t, "task", "list", "--lane", "building", "--goal", "goal-1", "--tag", "area/billing",
		"--assignee", "me", "--waiting=false", "--search", "export", "--limit", "5", "--page-token", "2")
	require.NoError(t, err)
	want := &reliantv1.ListWorkTasksRequest{
		OrgId: "org-acme", LaneIds: []string{"lane-building"}, GoalId: proto.String("goal-1"), TagId: proto.String("tag-billing"),
		Assignee: &reliantv1.WorkAssignee{Kind: reliantv1.WorkAssigneeKind_WORK_ASSIGNEE_KIND_PERSON, Id: "user-me"},
		Waiting:  proto.Bool(false), Search: proto.String("export"), PageSize: 5, PageToken: "2",
	}
	assert.True(t, proto.Equal(want, f.listed), "got %v", f.listed)

	_, _, err = execute(t, "task", "list", "--project", "Billing-App")
	require.NoError(t, err)
	assert.Equal(t, []string{"proj-1"}, f.listed.GetProjectIds())

	_, _, err = execute(t, "task", "list", "--category", "triage", "--assignee", "none")
	require.NoError(t, err)
	assert.Equal(t, []reliantv1.WorkLaneCategory{reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE}, f.listed.GetCategories())
	assert.True(t, f.listed.GetUnassigned())

	_, _, err = execute(t, "task", "list", "--lane", "Reviewing")
	assert.EqualError(t, err, `there is no lane "Reviewing". There are: "Triage" (id lane-triage), "Ready" (id lane-ready), "Building" (id lane-building)`)
}

func TestTaskCreateSaysItIsInTriage(t *testing.T) {
	f := newFakeWork()
	serveFakeWork(t, f)
	notes := filepath.Join(t.TempDir(), "notes.md")
	require.NoError(t, os.WriteFile(notes, []byte("From a file.\n"), 0o600))

	stdout, _, err := execute(t, "task", "create", "--title", "Export invoices", "--description-file", notes, "--done-when", "It matches",
		"--priority", "high", "--goal", "goal-1", "--tag", "billing", "--assignee", "agent:builder")
	require.NoError(t, err)
	assert.Equal(t, "Created T-13 in organization org-acme. It is in Triage: someone accepts it in the app: https://app.example.test/o/org-acme/tasks/13\n", stdout)
	assert.Equal(t, "From a file.\n", f.created.GetDescription())
	assert.Equal(t, reliantv1.WorkPriority_WORK_PRIORITY_HIGH, f.created.GetPriority())
	assert.Equal(t, "goal-1", f.created.GetGoalId())
	assert.Equal(t, []string{"tag-billing"}, f.created.GetTagIds())
	assert.Equal(t, "builder", f.created.GetAssignee().GetId())
	assert.Empty(t, f.created.GetLaneId())
}

// A change is compare-and-set on the version read: a lost race is reported,
// never retried over the other change.
func TestTaskEditReportsALostRace(t *testing.T) {
	f := newFakeWork()
	serveFakeWork(t, f)

	stdout, _, err := execute(t, "task", "edit", "T-12", "--priority", "low", "--tag", "none", "--goal", "none", "--assignee", "none")
	require.NoError(t, err)
	assert.Equal(t, "Updated T-12 (now version 5)\n", stdout)
	require.Len(t, f.updates, 1)
	got := f.updates[0]
	assert.Equal(t, int32(4), got.GetExpectedVersion())
	assert.Nil(t, got.Title, "a field not passed is left alone")
	assert.Equal(t, "", got.GetGoalId())
	assert.NotNil(t, got.GoalId)
	assert.NotNil(t, got.GetTagIds())
	assert.Empty(t, got.GetTagIds().GetIds())
	assert.NotNil(t, got.GetAssignee())

	f.updates, f.err = nil, connect.NewError(connect.CodeAborted, nil)
	_, _, err = execute(t, "task", "edit", "T-12", "--title", "New", "--version", "3")
	assert.EqualError(t, err, "editing T-12: T-12 changed since it was read, so nothing was changed. Read it again with 'reliant task show T-12' and rerun")
	require.Len(t, f.updates, 1, "no retry")
	assert.Equal(t, int32(3), f.updates[0].GetExpectedVersion())
}

func TestTaskRefusalsSayWhereInTheApp(t *testing.T) {
	f := newFakeWork()
	serveFakeWork(t, f)
	const app = "only a person can do this, and the CLI acts as an agent. Do it in the app: https://app.example.test/o/org-acme/tasks/12"

	// Accepting a proposal: the server refuses the move out of triage.
	f.err = connect.NewError(connect.CodePermissionDenied, nil)
	_, _, err := execute(t, "task", "move", "T-12", "ready")
	assert.EqualError(t, err, "moving T-12 to Ready: "+app)
	assert.Equal(t, int32(4), f.moved.GetExpectedVersion())

	// A neighbour in the new lane is sent by its id.
	f.err = nil
	_, _, err = execute(t, "task", "move", "T-12", "Building", "--before", "T-9")
	require.NoError(t, err)
	assert.Equal(t, "task-9", f.moved.GetBeforeTaskId())
	assert.Nil(t, f.moved.AfterTaskId)

	f.err = svcerr.ToConnect(svcerr.WithReason(svcerr.PermissionDenied("only a person can clear a wait on a person or on failed attempts"), "human_only"))
	_, _, err = execute(t, "task", "wait", "clear", "T-12", "wait-person")
	assert.EqualError(t, err, "clearing T-12's wait: "+app)
}

func TestTaskWrites(t *testing.T) {
	f := newFakeWork()
	serveFakeWork(t, f)

	out, err := executeIn(t, "piped in\n", "task", "comment", "12")
	require.NoError(t, err)
	assert.Equal(t, "piped in\n", f.comment)
	assert.Contains(t, out, "Commented on T-12: https://app.example.test/o/org-acme/tasks/12")

	_, _, err = execute(t, "task", "link", "T-12", "https://github.com/acme/app/pull/8")
	require.NoError(t, err)
	assert.Equal(t, reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST, f.linked.GetKind())
	assert.Equal(t, "acme/app#8", f.linked.GetRef())
	assert.Equal(t, "https://github.com/acme/app/pull/8", f.linked.GetUrl())

	stdout, _, err := execute(t, "task", "link", "T-12", "T-9")
	require.NoError(t, err)
	assert.Equal(t, "task-9", f.linked.GetRef(), "a task link stores the task's id")
	assert.Contains(t, stdout, "Linked T-9 to T-12")

	_, _, err = execute(t, "task", "unlink", "T-12", "nothing")
	assert.ErrorContains(t, err, "Nothing was removed")

	_, _, err = execute(t, "task", "wait", "add", "T-12", "--person", "me", "--note", "ok?")
	require.NoError(t, err)
	assert.Equal(t, "user-me", f.waited.GetOnUserId())
	_, _, err = execute(t, "task", "wait", "add", "T-12", "--person", "any")
	require.NoError(t, err)
	assert.Empty(t, f.waited.GetOnUserId())
	_, _, err = execute(t, "task", "wait", "add", "T-12", "--on", "T-9")
	require.NoError(t, err)
	assert.Equal(t, "task-9", f.waited.GetOnTaskId())
	_, _, err = execute(t, "task", "wait", "add", "T-12")
	assert.ErrorContains(t, err, "one of --on, --person or --condition")

	stdout, _, err = execute(t, "task", "wait", "clear", "T-12", "T-9")
	require.NoError(t, err)
	assert.Equal(t, "Cleared T-12's wait on T-9\n", stdout)
	_, _, err = execute(t, "task", "wait", "clear", "T-12")
	assert.ErrorContains(t, err, "has 2 open waits")
}

// A server with no tasks, an organization without them and a server older than
// this command each get one line.
func TestTaskUnavailable(t *testing.T) {
	t.Run("older server without the service", func(t *testing.T) {
		serveTasks(t, "/", nil)
		_, _, err := execute(t, "task", "list")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "has no tasks: the server is older than this command")
		assert.NotContains(t, err.Error(), "\n")
	})

	t.Run("not enabled", func(t *testing.T) {
		f := newFakeWork()
		f.access = &reliantv1.GetWorkAccessResponse{}
		serveFakeWork(t, f)
		for _, args := range [][]string{{"task", "list"}, {"task", "list", "--org", "org-other"}} {
			_, _, err := execute(t, args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "tasks are not available")
			assert.NotContains(t, err.Error(), "\n")
		}
		assert.Nil(t, f.listed)
	})

	t.Run("server that does not say who you are", func(t *testing.T) {
		f := newFakeWork()
		f.access = &reliantv1.GetWorkAccessResponse{Enabled: true}
		serveFakeWork(t, f)
		_, _, err := execute(t, "task", "list")
		assert.ErrorContains(t, err, "pass --org <id>")
		assert.Nil(t, f.listed, "no request goes out for an unknown organization")

		_, _, err = execute(t, "task", "list", "--org", "org-named")
		require.NoError(t, err)
		assert.Equal(t, "org-named", f.listed.GetOrgId())
		_, _, err = execute(t, "task", "list", "--org", "org-named", "--assignee", "me")
		assert.ErrorContains(t, err, "name yourself by user id")

		stdout, _, err := execute(t, "task", "create", "--org", "org-named", "--title", "x")
		require.NoError(t, err)
		assert.Contains(t, stdout, "someone accepts it in the app: Tasks in the Reliant app")
	})
}

func TestTaskNamesAndRefs(t *testing.T) {
	for ref, want := range map[string]int64{"T-12": 12, "t12": 12, " 12 ": 12} {
		got, err := parseTaskNumber(ref)
		require.NoError(t, err, ref)
		assert.Equal(t, want, got, ref)
	}
	for _, ref := range []string{"", "T-0", "T-x", "12a", "-1", "99999999999999999999"} {
		_, err := parseTaskNumber(ref)
		assert.Error(t, err, ref)
	}

	two := []named{{id: "a", names: []string{"billing"}}, {id: "b", names: []string{"Billing"}}}
	_, err := resolveName("tag", "billing", two)
	assert.EqualError(t, err, `more than one tag is named "billing": "billing" (id a), "Billing" (id b). Name it by its id`)
	id, err := resolveName("tag", "b", two)
	require.NoError(t, err)
	assert.Equal(t, "b", id)

	for target, want := range map[string]reliantv1.WorkLinkKind{
		"acme/app#1":                      reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST,
		"https://github.com/a/b/pull/3":   reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST,
		"https://github.com/a/b/issues/3": reliantv1.WorkLinkKind_WORK_LINK_KIND_URL,
		"T-3":                             reliantv1.WorkLinkKind_WORK_LINK_KIND_TASK,
	} {
		kind, _, _, err := linkTarget(target, "")
		require.NoError(t, err, target)
		assert.Equal(t, want, kind, target)
	}
	kind, ref, address, err := linkTarget("https://github.com/a/b/pull/3", "pull_request")
	require.NoError(t, err)
	assert.Equal(t, []any{reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST, "a/b#3", "https://github.com/a/b/pull/3"}, []any{kind, ref, address})
	_, _, _, err = linkTarget("chat-123", "")
	assert.ErrorContains(t, err, "--kind")
	kind, ref, _, err = linkTarget("chat-123", "chat")
	require.NoError(t, err)
	assert.Equal(t, reliantv1.WorkLinkKind_WORK_LINK_KIND_CHAT, kind)
	assert.Equal(t, "chat-123", ref)
}

// The group help says what the CLI cannot do, and there is no command for it.
func TestTaskHasNoPersonOnlyCommands(t *testing.T) {
	cmd := newTaskCmd()
	assert.Contains(t, cmd.Long, "act as an agent")
	for _, name := range []string{"claim", "finish", "accept", "close"} {
		for _, sub := range cmd.Commands() {
			assert.NotEqual(t, name, strings.Fields(sub.Use)[0])
		}
	}
}
