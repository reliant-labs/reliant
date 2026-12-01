package engine_end_user

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// GetEndUser returns one end user of the app key's org; any other is
// NotFound.
func (s *Service) GetEndUser(
	ctx context.Context,
	req *connect.Request[pb.GetEndUserRequest],
) (*connect.Response[pb.GetEndUserResponse], error) {
	key, err := s.appKey(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	eu, err := s.lookup(ctx, key.OrgID, req.Msg)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get the end user"))
	}
	return connect.NewResponse(&pb.GetEndUserResponse{EndUser: endUserToProto(eu)}), nil
}
