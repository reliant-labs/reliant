package push

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListPushDevices returns the caller's devices and the key a browser
// subscribes with.
func (s *Service) ListPushDevices(
	ctx context.Context,
	_ *connect.Request[pb.ListPushDevicesRequest],
) (*connect.Response[pb.ListPushDevicesResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	key := s.deps.Sender.PublicKey()
	out := &pb.ListPushDevicesResponse{Available: key != "", VapidPublicKey: key}
	if key == "" {
		return connect.NewResponse(out), nil
	}
	devices, err := s.deps.Devices.ListPushDevices(ctx, userID, key)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	for _, d := range devices {
		out.Devices = append(out.Devices, toProto(d))
	}
	return connect.NewResponse(out), nil
}
