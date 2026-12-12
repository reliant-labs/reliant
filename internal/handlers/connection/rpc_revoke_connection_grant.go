package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func (s *Service) RevokeConnectionGrant(ctx context.Context, req *connect.Request[reliantv1.RevokeConnectionGrantRequest]) (*connect.Response[reliantv1.RevokeConnectionGrantResponse], error) {
	a, err := s.grantCaller(ctx, req.Msg.OwnerOrgId)
	if err != nil {
		return nil, err
	}
	grant, err := s.deps.Grants.RevokeGrant(ctx, a, req.Msg.GetConnectionId(), req.Msg.GetGrantId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	return connect.NewResponse(&reliantv1.RevokeConnectionGrantResponse{Grant: s.grantToProto(ctx, grant)}), nil
}
