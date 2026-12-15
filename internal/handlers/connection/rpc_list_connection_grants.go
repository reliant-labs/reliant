package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func (s *Service) ListConnectionGrants(ctx context.Context, req *connect.Request[reliantv1.ListConnectionGrantsRequest]) (*connect.Response[reliantv1.ListConnectionGrantsResponse], error) {
	a, err := s.grantCaller(ctx, req.Msg.OwnerOrgId)
	if err != nil {
		return nil, err
	}
	_, grants, err := s.deps.Grants.ListGrants(ctx, a, req.Msg.GetConnectionId(), req.Msg.GetIncludeRevoked())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	out := make([]*reliantv1.ConnectionGrant, 0, len(grants))
	for i := range grants {
		out = append(out, s.grantToProto(ctx, &grants[i]))
	}
	return connect.NewResponse(&reliantv1.ListConnectionGrantsResponse{Grants: out}), nil
}
