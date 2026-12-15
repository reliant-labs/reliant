package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func (s *Service) SetAttendedAgentAccess(ctx context.Context, req *connect.Request[reliantv1.SetAttendedAgentAccessRequest]) (*connect.Response[reliantv1.SetAttendedAgentAccessResponse], error) {
	a, err := s.grantCaller(ctx, req.Msg.OwnerOrgId)
	if err != nil {
		return nil, err
	}
	grant, err := s.deps.Grants.SetAttendedAgentAccess(ctx, a, req.Msg.GetConnectionId(), req.Msg.GetEnabled())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	resp := &reliantv1.SetAttendedAgentAccessResponse{}
	if grant != nil {
		resp.Grant = s.grantToProto(ctx, grant)
	}
	return connect.NewResponse(resp), nil
}
