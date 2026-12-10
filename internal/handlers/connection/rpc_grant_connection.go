package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
)

// GrantConnection lets one workflow use a connection, at the workflow's
// digest as the server computes it now. Refused with the error reason
// connection_grant_digest_changed when reviewed_digest is not that digest, and
// connection_grant_review_required when it is not given.
func (s *Service) GrantConnection(ctx context.Context, req *connect.Request[reliantv1.GrantConnectionRequest]) (*connect.Response[reliantv1.GrantConnectionResponse], error) {
	a, err := s.grantCallerFor(ctx, req.Msg.OwnerOrgId, req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	p, err := workflowPrincipalFromProto(req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	g := connectiongrants.Grant{Principal: p}
	if req.Msg.ReviewedDigest != nil {
		g.ReviewedDigest = req.Msg.GetReviewedDigest()
	}
	grant, err := s.deps.Grants.GrantWorkflow(ctx, a, req.Msg.GetConnectionId(), g)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	return connect.NewResponse(&reliantv1.GrantConnectionResponse{Grant: s.grantToProto(ctx, grant)}), nil
}
