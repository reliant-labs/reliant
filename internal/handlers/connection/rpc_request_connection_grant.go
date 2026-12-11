package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RequestConnectionGrant asks the connection's administrators to grant a
// workflow access, for any live member of the connection's organization (or
// its owner).
func (s *Service) RequestConnectionGrant(ctx context.Context, req *connect.Request[reliantv1.RequestConnectionGrantRequest]) (*connect.Response[reliantv1.RequestConnectionGrantResponse], error) {
	a, err := s.grantCallerFor(ctx, req.Msg.OwnerOrgId, req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	p, err := workflowPrincipalFromProto(req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	r, err := s.deps.Grants.RequestAccess(ctx, a, req.Msg.GetConnectionId(), p, req.Msg.GetRunId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	return connect.NewResponse(&reliantv1.RequestConnectionGrantResponse{Request: s.requestToProto(ctx, r)}), nil
}
