package push

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RemovePushDevice stops notifications to one of the caller's devices.
func (s *Service) RemovePushDevice(
	ctx context.Context,
	req *connect.Request[pb.RemovePushDeviceRequest],
) (*connect.Response[pb.RemovePushDeviceResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if err := s.deps.Devices.RemovePushDevice(ctx, userID, req.Msg.GetDeviceId()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.RemovePushDeviceResponse{}), nil
}
