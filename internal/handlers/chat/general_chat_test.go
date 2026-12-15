package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/stretchr/testify/require"
)

func TestGeneralChatStartsWithoutProjectOrMachine(t *testing.T) {
	e := newStartDaemonEnv(t)
	response, err := e.start(t, func(r *pb.StartChatRequest) {
		r.GeneralChat, r.ProjectId, r.Workflow = true, "", ""
	})
	require.NoError(t, err)
	chat := response.Msg.GetChat()
	require.True(t, chat.GetGeneralChat())
	require.True(t, chat.GetNoMachine())
	require.Empty(t, chat.GetActiveDaemonId())
	require.NotEqual(t, e.projectID, chat.GetProjectId())
	project, err := e.svc.deps.ProjectRows.GetProject(e.ctx, chat.GetProjectId())
	require.NoError(t, err)
	require.True(t, project.SystemGeneralChat)
	require.Len(t, e.temporal.inputs, 1)
	require.NotContains(t, e.temporal.inputs[0].Inputs, "session_daemon_id")
}

func TestGeneralChatRejectsScopedLaunches(t *testing.T) {
	e := newStartDaemonEnv(t)
	for name, mutate := range map[string]func(*pb.StartChatRequest){
		"project":       func(r *pb.StartChatRequest) { r.ProjectId = e.projectID },
		"machine":       func(r *pb.StartChatRequest) { r.DaemonId = ptr.Of("machine") },
		"workflow":      func(r *pb.StartChatRequest) { r.Workflow = "builtin://agent" },
		"existing chat": func(r *pb.StartChatRequest) { r.ChatId = ptr.Of("existing") },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.start(t, func(r *pb.StartChatRequest) { r.GeneralChat = true; r.ProjectId = ""; r.Workflow = ""; mutate(r) })
			require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		})
	}
	_, err := e.start(t, func(r *pb.StartChatRequest) { r.Workflow = "builtin://conversation" })
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}
