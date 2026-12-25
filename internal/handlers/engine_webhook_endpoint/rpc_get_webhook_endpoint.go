package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// GetWebhookEndpoint returns one of the caller's org's endpoints; another
// org's is NotFound.
func (s *Service) GetWebhookEndpoint(
	ctx context.Context,
	req *connect.Request[pb.GetWebhookEndpointRequest],
) (*connect.Response[pb.GetWebhookEndpointResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	ep, err := s.deps.Webhooks.GetEndpoint(ctx, c, req.Msg.GetEndpointId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetWebhookEndpointResponse{Endpoint: endpointToProto(ep)}), nil
}
