package engine_end_user

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// ListEndUsers lists the app key's org's end users, by external id.
func (s *Service) ListEndUsers(
	ctx context.Context,
	req *connect.Request[pb.ListEndUsersRequest],
) (*connect.Response[pb.ListEndUsersResponse], error) {
	key, err := s.appKey(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	rows, next, err := s.deps.EndUsers.List(ctx, key.OrgID, int(req.Msg.GetPageSize()), req.Msg.GetPageToken())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list end users"))
	}
	resp := &pb.ListEndUsersResponse{EndUsers: make([]*pb.EndUser, 0, len(rows)), NextPageToken: next}
	for _, eu := range rows {
		resp.EndUsers = append(resp.EndUsers, endUserToProto(eu))
	}
	return connect.NewResponse(resp), nil
}
