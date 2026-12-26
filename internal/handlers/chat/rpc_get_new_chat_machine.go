package chat

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
)

// GetNewChatMachine previews where StartChat would place a new chat that names
// no machine (chat_new_machine.go).
func (s *Service) GetNewChatMachine(
	ctx context.Context,
	req *connect.Request[pb.GetNewChatMachineRequest],
) (*connect.Response[pb.GetNewChatMachineResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if req.Msg.GetProjectId() == "" {
		return nil, svcerr.InvalidArgument("project_id is required")
	}
	project, err := s.ownedProject(ctx, userID, req.Msg.GetProjectId())
	if err != nil {
		return nil, err
	}
	if project.NoCheckout {
		// Its chats run with no machine.
		return connect.NewResponse(&pb.GetNewChatMachineResponse{}), nil
	}
	spec := launch.Spec{OwnerUserID: userID, ProjectID: project.ID, Workflow: req.Msg.GetWorkflow()}
	placed, err := s.placeNewChat(ctx, core.TriggerEventKindChatStart, spec, req.Msg.GetAttachedProjectIds(), false)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to choose a machine"))
	}
	leastBusy := placed.LeastBusy()
	if leastBusy == "" {
		// None can take a chat: asking for the least busy one then gets what
		// asking for none gets.
		leastBusy = placed.DaemonID
	}
	resp := &pb.GetNewChatMachineResponse{DaemonId: placed.DaemonID, Automatic: placed.Automatic, LeastBusyDaemonId: leastBusy}
	for _, m := range placed.Machines {
		resp.Machines = append(resp.Machines, &pb.NewChatMachine{
			DaemonId: m.DaemonID, LiveRuns: uint32(max(m.LiveRuns, 0)), Cpus: m.CPUs, PassedOver: m.PassedOver,
		})
	}
	return connect.NewResponse(resp), nil
}
