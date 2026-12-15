package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
)

// DecideConnectionGrantRequest approves or denies a pending request.
// Refused with the error reasons connection_grant_request_stale,
// connection_grant_reviewed_digest_mismatch and
// connection_grant_digest_unavailable.
func (s *Service) DecideConnectionGrantRequest(ctx context.Context, req *connect.Request[reliantv1.DecideConnectionGrantRequestRequest]) (*connect.Response[reliantv1.DecideConnectionGrantRequestResponse], error) {
	a, err := s.grantCaller(ctx, req.Msg.OwnerOrgId)
	if err != nil {
		return nil, err
	}
	d := connectiongrants.Decision{RequestID: req.Msg.GetId(), Approve: req.Msg.GetApprove()}
	if req.Msg.ReviewedDigest != nil {
		d.ReviewedDigest = req.Msg.GetReviewedDigest()
	}
	decided, grant, err := s.deps.Grants.Decide(ctx, a, d)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	resp := &reliantv1.DecideConnectionGrantRequestResponse{Request: s.requestToProto(ctx, decided)}
	if grant != nil {
		resp.Grant = s.grantToProto(ctx, grant)
	}
	return connect.NewResponse(resp), nil
}
