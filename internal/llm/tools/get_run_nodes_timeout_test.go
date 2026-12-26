package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/threads"
)

// getRunWithNodes is get_run on an ended run whose node attempts are read by
// nodes. Everything else about the run can be read.
func getRunWithNodes(status db.WorkflowStatus, wf db.Workflow, nodes func(context.Context) ([]*db.StepExecution, error)) *getRunTool {
	repo := &MockgetRunStore{
		GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
			return &db.Chat{ID: id, UserID: "owner", WorkflowID: ptr.Of("root"), RootStatus: status}, nil
		},
		GetLatestContextWindowFunc: func(_ context.Context, id string) (*db.ContextWindow, error) {
			return &db.ContextWindow{ID: "window", ThreadID: id}, nil
		},
		GetMessagesByContextWindowFunc: func(context.Context, string, *int64) ([]*db.Message, error) {
			return []*db.Message{{ID: "answer", Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT}}, nil
		},
		ListContentBlocksFunc: func(context.Context, string) ([]*db.MessageContentBlock, error) {
			return []*db.MessageContentBlock{{BlockType: pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: ptr.Of("the last thing said")}}, nil
		},
		ListRunNodeExecutionsFunc: func(ctx context.Context, _ string, _ int) ([]*db.StepExecution, error) { return nodes(ctx) },
	}
	workflows := &MockRunWorkflows{LoadWorkflowFunc: func(context.Context, string) (*db.Workflow, error) { return &wf, nil }}
	return &getRunTool{repo: repo, workflows: workflows, threads: threads.New(threads.Deps{Repo: repo})}
}

// blockedNodes never answers: it returns once its context is done.
func blockedNodes(ctx context.Context) ([]*db.StepExecution, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A run with very many node attempts can take minutes to read them. get_run
// then answers without them, and never presents "not read" as "none ran".
func TestGetRunLeavesOutNodesThatTakeTooLong(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   db.WorkflowStatus
		wf       db.Workflow
		attempts int
		want     []string
	}{
		{
			name:   "failed",
			status: db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonFailed},
			wf:     db.Workflow{FailureDetail: ptr.Of("the deploy was refused"), RunOutcome: ptr.Of(core.RunOutcomeFailed)},
			want:   []string{"State: failed\nFailure: the deploy was refused\nOutcome: failed\n"},
		},
		{
			name:   "failure handled",
			status: db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonCompleted},
			wf:     db.Workflow{RunOutcome: ptr.Of(core.RunOutcomeFailureHandled)},
			want:   []string{"State: completed\nOutcome: failure_handled: the run completed, but a node in it failed and its failure path ran. Which one is not known here, because the nodes were left out.\n"},
		},
		{
			// There is no attempt to make room for: the last message stays.
			name:     "one attempt asked for",
			status:   db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonCompleted},
			attempts: 1,
			want:     []string{"State: completed\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				resp, err := getRunWithNodes(tc.status, tc.wf, blockedNodes).Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target", Attempts: tc.attempts})
				require.NoError(t, err)
				require.False(t, resp.IsError, resp.Content)
				require.Equal(t, getRunNodesTimeout, time.Since(start))

				for _, want := range append(tc.want, "Last assistant message:\nthe last thing said\n", "Nodes: left out, because reading them took longer than 10s.") {
					require.Contains(t, resp.Content, want)
				}
				for _, wrong := range []string{"before its first node ran", "No recorded nodes yet", "Look for the failed node below", "No attempt listed below"} {
					require.NotContains(t, resp.Content, wrong)
				}

				var detail RunDetail
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
				require.True(t, detail.NodesOmitted)
				require.False(t, detail.NodesTruncated)
				require.NotNil(t, detail.Nodes, "nodes stays a list")
				require.Empty(t, detail.Nodes)
			})
		})
	}
}

// Only the read's own limit leaves the nodes out. A call that was cancelled or
// ran out of its own time, and any other database error, is still an error.
func TestGetRunStillReportsNodesItCouldNotRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		call  func(context.Context) (context.Context, context.CancelFunc)
		nodes func(context.Context) ([]*db.StepExecution, error)
		want  string
	}{
		{
			name: "the call was cancelled",
			call: func(ctx context.Context) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(ctx)
				time.AfterFunc(time.Second, cancel)
				return ctx, cancel
			},
			nodes: blockedNodes,
			want:  "context canceled",
		},
		{
			name: "the call ran out of time",
			call: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			nodes: blockedNodes,
			want:  "context deadline exceeded",
		},
		{
			name:  "the database refused",
			call:  context.WithCancel,
			nodes: func(context.Context) ([]*db.StepExecution, error) { return nil, errors.New("connection refused") },
			want:  "connection refused",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rc := callerRC("caller", "tc")
				ctx, cancel := tc.call(rc.Context)
				defer cancel()
				status := db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonFailed}
				resp, err := getRunWithNodes(status, db.Workflow{}, tc.nodes).Execute(rc.WithContext(ctx), GetRunParams{RunID: "target"})
				require.NoError(t, err)
				require.True(t, resp.IsError)
				require.Equal(t, "Could not read the run's nodes: "+tc.want, resp.Content)
			})
		})
	}
}
