package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/ptr"

	"github.com/reliant-labs/reliant/internal/threads"

	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
)

func TestGetRunNodeOutput(t *testing.T) {
	rows := []*db.StepExecution{{ID: "a", WorkflowID: "root", StepID: "gate", ActivityName: "ExecuteRunStep", ExitCode: ptr.Of(int64(2)), DurationMs: ptr.Of(int64(53)), OutputJSON: ptr.Of(`{"stdout":"building","stderr":"password=hidden\ncompile failed"}`)}}
	var b strings.Builder
	listRunNodes(rundiagnostics.Nodes(rows), 0, 0, false).write(&b, true, false)
	require.Contains(t, b.String(), "gate [failed] (workflow root, attempt 0, 53 ms, exit 2)")
	require.Contains(t, b.String(), "stdout (tail):\nbuilding")
	require.Contains(t, b.String(), "stderr (tail):\n[REDACTED: credential-bearing diagnostic omitted]")
	require.NotContains(t, b.String(), "hidden")
	require.Contains(t, b.String(), "Older node attempts omitted")
}

func TestGetRunDoesNotReadForeignNodes(t *testing.T) {
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		user := "owner"
		if id == "target" {
			user = "foreign"
		}
		return &db.Chat{ID: id, UserID: user}, nil
	}
	called := false
	repo.ListRunNodeExecutionsFunc = func(context.Context, string, int) ([]*db.StepExecution, error) { called = true; return nil, nil }
	resp, err := (&getRunTool{repo: repo}).Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target"})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.False(t, called)
}

func TestGetRunExecuteIncludesNodeMetadata(t *testing.T) {
	root := "root"
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", WorkflowID: &root}, nil
	}
	repo.GetLatestContextWindowFunc = func(context.Context, string) (*db.ContextWindow, error) {
		return nil, svcerr.NotFound("context window")
	}
	repo.ListRunNodeExecutionsFunc = func(_ context.Context, id string, limit int) ([]*db.StepExecution, error) {
		require.Equal(t, root, id)
		return []*db.StepExecution{{ID: "step", StepID: "gate", ActivityName: "ExecuteRunStep", ExitCode: ptr.Of(int64(2)), OutputJSON: ptr.Of(`{"stderr":"token=hidden"}`)}}, nil
	}
	resp, err := (&getRunTool{repo: repo, threads: threads.New(threads.Deps{Repo: repo})}).Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	require.Len(t, detail.Nodes, 1)
	require.Equal(t, "failed", detail.Nodes[0].Status)
	require.NotContains(t, resp.Metadata, "hidden")
	require.Contains(t, resp.Content, "Nodes (newest attempts first)")
}

// A run parked on a usage limit has an ACTIVE root, so its state alone reads
// "running"; get_run must say what it is waiting for and that it can be
// cancelled (prod chat 10c43cfa sat in that wait for 2.5h).
func TestGetRunReportsAUsageLimitWait(t *testing.T) {
	root := "root"
	activity := int(pb.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT)
	resumes := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", WorkflowID: &root, Activity: &activity,
			UsageLimitProvider: "Claude subscription", UsageLimitResumesAt: &resumes,
			RootStatus: db.WorkflowStatus{State: db.WorkflowStateActive}}, nil
	}
	repo.GetLatestContextWindowFunc = func(context.Context, string) (*db.ContextWindow, error) {
		return nil, svcerr.NotFound("context window")
	}
	repo.ListRunNodeExecutionsFunc = func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil }
	resp, err := (&getRunTool{repo: repo, threads: threads.New(threads.Deps{Repo: repo})}).Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "State: running\n")
	require.Contains(t, resp.Content, "Waiting: waiting for usage limit (Claude subscription), retries by itself at 2026-10-28T09:00:00Z. It is live: control_run cancel stops it")
	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	require.Equal(t, "waiting for usage limit", detail.Waiting)
	require.Equal(t, "2026-10-28T09:00:00Z", detail.UsageLimitRetriesAt)
}

// Bugs fe84af3c / eef49267: release-forge run 5104d4ee failed in the second it
// was created, with no node attempts, and get_run said only "State failed, No
// recorded nodes yet". A failed run reports the reason recorded on the run
// itself, and says the run never reached a node.
func TestGetRunReportsWhyARunFailedBeforeItsFirstNode(t *testing.T) {
	root := "root"
	reason := "workflow input validation failed: validation failed with 1 error(s):\n  1. release-forge.inputs.asap: input 'asap' expects boolean, got string \"true\""
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", WorkflowID: &root,
			RootStatus: db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonFailed}}, nil
	}
	workflows := &MockRunWorkflows{LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
		require.Equal(t, root, id)
		return &db.Workflow{ID: id, FailureDetail: &reason}, nil
	}}
	repo.GetLatestContextWindowFunc = func(context.Context, string) (*db.ContextWindow, error) {
		return nil, svcerr.NotFound("context window")
	}
	repo.ListRunNodeExecutionsFunc = func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil }

	resp, err := (&getRunTool{repo: repo, workflows: workflows, threads: threads.New(threads.Deps{Repo: repo})}).Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "State: failed\nFailure: workflow input validation failed")
	require.Contains(t, resp.Content, "input 'asap' expects boolean")
	require.Contains(t, resp.Content, "None: the run failed before its first node ran")
	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	require.Equal(t, reason, detail.Failure)
}

func TestRunNodesEmptyIsExplicit(t *testing.T) {
	var b strings.Builder
	listRunNodes([]*pb.RunNodeExecution{}, 0, 0, false).write(&b, false, false)
	require.Contains(t, b.String(), "No recorded nodes yet")
}

// Bug 938cc4e2: a run that went through an inline sub-workflow and then ended
// at an `outcome: failure` save_message showed only the sub-workflow's
// children and a generic failure. Every node attempt is listed — the nested
// children by path, and the node after the sub-workflow with the redacted text
// it wrote as the error.
func TestGetRunShowsNestedNodesAndTheDeclaringNode(t *testing.T) {
	rows := []*db.StepExecution{
		{ID: "s", WorkflowID: "root", StepID: "stopped", ActivityName: "SaveMessage", Attempt: ptr.Of(int32(1)),
			Success:      ptr.Of(false),
			ErrorMessage: ptr.Of("declared the run's outcome: failure"),
			OutputJSON:   ptr.Of(`{"message":"Review did not finish: Bearer abcdefghijklmnop"}`)},
		{ID: "c", WorkflowID: "root", StepID: "confirm", ActivityName: "GitHubAction", Success: ptr.Of(true)},
		{ID: "l", WorkflowID: "root", StepID: "call_llm", NodePath: ptr.Of("review.agent_loop.call_llm"),
			ActivityName: "CallLLM", Success: ptr.Of(true), LoopIteration: ptr.Of(int64(3))},
	}
	var b strings.Builder
	listRunNodes(rundiagnostics.Nodes(rows), 0, 0, false).write(&b, false, false)
	out := b.String()
	require.Contains(t, out, "- stopped [failed]")
	require.Contains(t, out, "Error: declared the run's outcome: failure: Review did not finish: Bearer [REDACTED]")
	require.NotContains(t, out, "abcdefghijklmnop")
	require.Contains(t, out, "- confirm [completed]")
	require.Contains(t, out, "- review.agent_loop.call_llm [completed] (workflow root, attempt 0, iteration 3)")
}

// Bug 709aa4d4: a node attempt row is written only when the attempt finishes,
// so while a released attempt's retry waited 13 minutes on its reattached
// command, get_run showed only "deploy [failed] attempt 1 ... RunStepReleased"
// and the run read as lost. A live run says a retry is expected; an ended
// run, or a node with a newer attempt recorded, shows the rows as they are.
func TestGetRunShowsTheRetryOfAReleasedAttempt(t *testing.T) {
	released := &db.StepExecution{ID: "r", WorkflowID: "root", StepID: "deploy", ActivityName: "RunStep", Attempt: ptr.Of(int32(1)),
		Success: ptr.Of(false), ErrorMessage: ptr.Of("RunStepReleased, retryable: true: this attempt was released before the command's result came back")}
	retry := "- deploy [retry expected] (workflow root, attempt 2: attempt 1 was released"

	var b strings.Builder
	listRunNodes(rundiagnostics.Nodes([]*db.StepExecution{released}), 0, 0, true).write(&b, false, false)
	require.Contains(t, b.String(), retry)
	require.Contains(t, b.String(), "- deploy [failed] (workflow root, attempt 1")
	// A released row alone establishes neither attachment nor a running
	// command (#4166 review B1): the line says that state is unknown.
	require.Contains(t, b.String(), "whether the retry has started, reattached to the command, or the command is still running is unknown")
	require.NotContains(t, b.String(), "[retrying]")
	require.NotContains(t, b.String(), "which is still running")
	require.NotContains(t, b.String(), ": reattached to the command")

	b.Reset()
	listRunNodes(rundiagnostics.Nodes([]*db.StepExecution{released}), 0, 0, false).write(&b, false, true)
	require.NotContains(t, b.String(), "[retry expected]", "an ended run has no retry underway")

	done := &db.StepExecution{ID: "d", WorkflowID: "root", StepID: "deploy", ActivityName: "RunStep", Attempt: ptr.Of(int32(2)), Success: ptr.Of(true)}
	b.Reset()
	listRunNodes(rundiagnostics.Nodes([]*db.StepExecution{done, released}), 0, 0, true).write(&b, false, false)
	require.NotContains(t, b.String(), "[retry expected]", "the retry's own row is listed once it finished")
}

// A completed run whose outcome is failure_handled says to look for the failed
// node, so the node that reported is_error is listed failed with its error. When
// no listed attempt shows it, get_run does not point at one.
func TestGetRunListsTheNodeBehindAHandledFailure(t *testing.T) {
	root := "root"
	outcome := core.RunOutcomeFailureHandled
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", WorkflowID: &root,
			RootStatus: db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonCompleted}}, nil
	}
	repo.GetLatestContextWindowFunc = func(context.Context, string) (*db.ContextWindow, error) {
		return nil, svcerr.NotFound("context window")
	}
	output := `{"is_error":true,"content":"start_run requires a trusted root trigger"}`
	repo.ListRunNodeExecutionsFunc = func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{{ID: "step", WorkflowID: root, StepID: "launch", ActivityName: "Action",
			Success: ptr.Of(true), OutputJSON: ptr.Of(output)}}, nil
	}
	workflows := &MockRunWorkflows{LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
		return &db.Workflow{ID: id, RunOutcome: &outcome}, nil
	}}
	get := func() string {
		resp := callRunTool(t, NewGetRunTool(repo, workflows), callerRC("caller", "tc"), GetRunToolName, GetRunParams{RunID: "target"})
		require.False(t, resp.IsError, resp.Content)
		return resp.Content
	}

	content := get()
	require.Contains(t, content, "its failure path ran. Look for the failed node below.\n")
	require.Contains(t, content, "- launch [failed] (workflow root, attempt 0)\n  Error: start_run requires a trusted root trigger\n")

	output = `{"_diagnostic_omitted":true}`
	content = get()
	require.Contains(t, content, "No attempt listed below shows it")
	require.NotContains(t, content, "Look for the failed node below")
}

// noUnreadRunMessages answers for a run no other run wrote to.
func noUnreadRunMessages(context.Context, string) (int64, error) { return 0, nil }
