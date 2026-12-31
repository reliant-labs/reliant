package run_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/reliant-labs/reliant/internal/ptr"

	"connectrpc.com/connect"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/stretchr/testify/require"
)

func TestGetRunProjectsPreNodeFailure(t *testing.T) {
	const detail = "workflow input count: expected number, got string"
	workflows := &run.MockWorkflowLoader{
		LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
			failure := detail
			return &db.Workflow{ID: id, ChatID: "chat", Status: db.Failed(), FailureDetail: &failure}, nil
		},
	}
	repo := &run.MockRepository{
		SumRunCommandUsageFunc: func(context.Context, string) (commandusage.Usage, error) { return commandusage.Usage{}, nil },
		ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
			return nil, nil
		},
	}
	svc := run.NewTestRun(t, run.WithRunDeps(run.Deps{Repo: repo, Workflows: workflows, ChatViews: ownedChatViews()}))
	resp, err := svc.GetRun(run.AuthedContext(t), connect.NewRequest(&pb.GetRunRequest{RunId: "root"}))
	require.NoError(t, err)
	require.Empty(t, resp.Msg.Nodes, "failure happened before any node started")
	require.Equal(t, detail, resp.Msg.Run.GetFailureDetail())
	require.Nil(t, resp.Msg.Usage)
}

func TestGetRunProjectsBoundedNodesAfterOwnership(t *testing.T) {
	workflows := &run.MockWorkflowLoader{
		LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
			return &db.Workflow{ID: id, ChatID: "chat"}, nil
		},
	}
	repo := &run.MockRepository{
		SumRunCommandUsageFunc: func(context.Context, string) (commandusage.Usage, error) {
			return commandusage.Usage{CPUMs: ptr.Of(int64(9))}, nil
		},
		ListRunNodeExecutionsFunc: func(_ context.Context, id string, limit int) ([]*db.StepExecution, error) {
			require.Equal(t, "root", id)
			require.Equal(t, rundiagnostics.RecordLimit+1, limit)
			rows := make([]*db.StepExecution, limit)
			for i := range rows {
				rows[i] = &db.StepExecution{ID: "attempt", StepID: "build", ActivityName: "ExecuteRunStep", CPUMs: ptr.Of(int64(4)), ExitCode: ptr.Of(int64(1)), OutputJSON: ptr.Of(`{"stderr":"AWS_SECRET_ACCESS_KEY=hidden","stdout":"failed build"}`)}
			}
			return rows, nil
		},
	}
	svc := run.NewTestRun(t, run.WithRunDeps(run.Deps{Repo: repo, Workflows: workflows, ChatViews: ownedChatViews()}))
	resp, err := svc.GetRun(run.AuthedContext(t), connect.NewRequest(&pb.GetRunRequest{RunId: "root"}))
	require.NoError(t, err)
	require.True(t, resp.Msg.NodesTruncated)
	require.Len(t, resp.Msg.Nodes, rundiagnostics.RecordLimit)
	require.Equal(t, "failed", resp.Msg.Nodes[0].Status)
	require.Equal(t, "[REDACTED: credential-bearing diagnostic omitted]", resp.Msg.Nodes[0].StderrTail)
	require.Equal(t, "failed build", resp.Msg.Nodes[0].StdoutTail)
	require.Equal(t, int64(9), resp.Msg.Usage.GetCpuMs())
	require.Nil(t, resp.Msg.Usage.WrittenBytes, "a figure that is not known is unset")
	require.Equal(t, int64(4), resp.Msg.Nodes[0].Usage.GetCpuMs())
}

// A root run carries its chat's activity, which says what its state does not:
// a failed run may be queued for its machine. A sub-run has no activity of its
// own.
func TestGetRunCarriesTheActivityOfARootRun(t *testing.T) {
	workflows := &run.MockWorkflowLoader{
		LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
			wf := &db.Workflow{ID: id, ChatID: "chat", Status: db.Failed()}
			if id == "child" {
				wf.ParentID = ptr.Of("root")
			}
			return wf, nil
		},
	}
	repo := &run.MockRepository{
		SumRunCommandUsageFunc:    func(context.Context, string) (commandusage.Usage, error) { return commandusage.Usage{}, nil },
		ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil },
	}
	views := &run.MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "test-user", Activity: ptr.Of(int(pb.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE))}, nil
	}}
	svc := run.NewTestRun(t, run.WithRunDeps(run.Deps{
		Logger: slog.Default(), Config: &config.Config{}, Repo: repo, RunLists: &run.MockRunLists{},
		Workflows: workflows, ChatRows: &run.MockChatRows{}, ChatViews: views, Chats: &run.MockChat{},
	}))
	for id, want := range map[string]pb.ChatActivity{
		"root":  pb.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE,
		"child": pb.ChatActivity_CHAT_ACTIVITY_IDLE,
	} {
		resp, err := svc.GetRun(run.AuthedContext(t), connect.NewRequest(&pb.GetRunRequest{RunId: id}))
		require.NoError(t, err)
		require.Equal(t, want, resp.Msg.Run.GetActivity(), id)
	}
}

// ownedChatViews reads every chat as the test user's.
func ownedChatViews() *run.MockChatViews {
	return &run.MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "test-user"}, nil
	}}
}
