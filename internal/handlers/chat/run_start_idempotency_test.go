package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// Exercise StartRun through the real chat handler, launcher and key store:
// rejecting a malformed start must not consume its key forever.
func TestStartRunCorrectedDelegatedRefusalReusesKey(t *testing.T) {
	testkit.Slow(t, "starts a run through the chat handler and Postgres")
	e := newStartDaemonEnv(t)
	svc, err := run.New(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{}, Repo: rowreads.WithRepo(e.repo),
		RunLists:  store.NewRunListExtStore(e.repo.ORM()),
		Workflows: store.NewWorkflowExtStore(e.repo.ORM()),
		ChatRows:  store.NewChatExtStore(e.repo.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(e.repo.ORM()),
		Chats:     e.svc,
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(e.repo.ORM())}),
	})
	require.NoError(t, err)
	req := &pb.StartRunRequest{
		Workflow: "builtin://agent", IdempotencyKey: proto.String("corrected-start"),
		// A nonempty interactive seed without a user turn is malformed.
		// An empty seed now intentionally takes the workflow-only start path.
		Messages: []*pb.InputMessage{{Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, Content: "not a user turn"}},
		Inputs:   map[string]*structpb.Value{"model": mustStructValue(t, map[string]interface{}{"id": "mock"})},
	}
	_, err = svc.StartRun(e.ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	require.Contains(t, err.Error(), "at least one user message")
	require.Empty(t, e.temporal.inputs)

	req.Messages = []*pb.InputMessage{{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "hello"}}
	started, err := svc.StartRun(e.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.NotEmpty(t, started.Msg.Run.Id)
	replayed, err := svc.StartRun(e.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, started.Msg.Run.Id, replayed.Msg.Run.Id)
	require.Len(t, e.temporal.inputs, 1, "corrected start and retry must launch exactly once")
}
