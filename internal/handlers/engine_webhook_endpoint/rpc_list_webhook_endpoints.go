package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// ListWebhookEndpoints lists the caller's org's endpoints, oldest first.
func (s *Service) ListWebhookEndpoints(
	ctx context.Context,
	req *connect.Request[pb.ListWebhookEndpointsRequest],
) (*connect.Response[pb.ListWebhookEndpointsResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	eps, err := s.deps.Webhooks.ListEndpoints(ctx, c)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.ListWebhookEndpointsResponse{}
	for _, ep := range eps {
		out.Endpoints = append(out.Endpoints, endpointToProto(ep))
	}
	return connect.NewResponse(out), nil
}
