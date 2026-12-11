package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
)

func (s *Service) ListConnectionGrantRequests(ctx context.Context, req *connect.Request[reliantv1.ListConnectionGrantRequestsRequest]) (*connect.Response[reliantv1.ListConnectionGrantRequestsResponse], error) {
	a, err := s.grantCaller(ctx, req.Msg.OwnerOrgId)
	if err != nil {
		return nil, err
	}
	f := connectiongrants.RequestFilter{ConnectionID: req.Msg.GetConnectionId(), Limit: int(req.Msg.GetLimit())}
	if req.Msg.Status != nil {
		f.Status = requestStatusFromProto(req.Msg.GetStatus())
	}
	if tok := req.Msg.GetPageToken(); tok != "" {
		if f.After, err = decodeRequestPageToken(tok); err != nil {
			return nil, err
		}
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 100
	}
	// One more than a page, to know whether older requests remain.
	f.Limit++
	reqs, _, err := s.deps.Grants.ListRequests(ctx, a, f)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	resp := &reliantv1.ListConnectionGrantRequestsResponse{}
	if len(reqs) >= f.Limit {
		reqs = reqs[:f.Limit-1]
		resp.NextPageToken = encodeRequestPageToken(reqs[len(reqs)-1])
	}
	for i := range reqs {
		resp.Requests = append(resp.Requests, s.requestToProto(ctx, &reqs[i]))
	}
	return connect.NewResponse(resp), nil
}
