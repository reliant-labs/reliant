package engine_run

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CancelRun hard-stops a run through reliant.v1's RunService
// (Runs.CancelRun), after the same read GetRun makes (so a run the caller may
// not see is NotFound here too). A run that has already ended is answered as
// it is, and nothing is canceled. A failed run queued for its machine has not
// ended: it starts again when the machine connects, so it is canceled.
func (s *Service) CancelRun(
	ctx context.Context,
	req *connect.Request[pb.CancelRunRequest],
) (*connect.Response[pb.CancelRunResponse], error) {
	_, orgID, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}
	run, activity, err := s.readRunAndActivity(ctx, orgID, req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	queued := run.GetStatus() == pb.RunStatus_RUN_STATUS_FAILED && activity == reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE
	if isTerminal(run.GetStatus()) && !queued {
		return connect.NewResponse(&pb.CancelRunResponse{Run: run}), nil
	}
	if _, err := s.deps.Runs.CancelRun(ctx, connect.NewRequest(&reliantv1.CancelRunRequest{RunId: run.GetId()})); err != nil {
		return nil, err
	}
	after, err := s.readRun(ctx, orgID, run.GetId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CancelRunResponse{Run: after}), nil
}
