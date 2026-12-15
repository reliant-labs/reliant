package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetItemThread returns a sent email's stored thread and its reply state;
// with refresh, the sender's own Gmail is read first
// (Service.GetItemThread).
func (s *Service) GetItemThread(
	ctx context.Context,
	req *connect.Request[pb.GetItemThreadRequest],
) (*connect.Response[pb.GetItemThreadResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	thread, err := s.deps.Service.GetItemThread(ctx, a, gtmsvc.GetItemThreadInput{ItemID: m.GetItemId(), Refresh: m.GetRefresh()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetItemThreadResponse{
		State:       threadStateOut(thread.State),
		Messages:    threadMessagesOut(thread.Messages),
		CanRefresh:  thread.CanRefresh,
		Refreshed:   thread.Refreshed,
		RefreshNote: thread.RefreshNote,
	}), nil
}
