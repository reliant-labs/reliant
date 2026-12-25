package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// DeleteWebhookEndpoint deletes an endpoint with its secrets and its
// delivery log.
func (s *Service) DeleteWebhookEndpoint(
	ctx context.Context,
	req *connect.Request[pb.DeleteWebhookEndpointRequest],
) (*connect.Response[pb.DeleteWebhookEndpointResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if err := s.deps.Webhooks.DeleteEndpoint(ctx, c, req.Msg.GetEndpointId()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.DeleteWebhookEndpointResponse{}), nil
}
