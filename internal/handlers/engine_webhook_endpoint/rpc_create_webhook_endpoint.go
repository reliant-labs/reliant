package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/webhookout"
)

// CreateWebhookEndpoint registers an endpoint in the caller's org and returns
// it with its signing secret, the only time the secret is returned.
func (s *Service) CreateWebhookEndpoint(
	ctx context.Context,
	req *connect.Request[pb.CreateWebhookEndpointRequest],
) (*connect.Response[pb.CreateWebhookEndpointResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	ep, secret, err := s.deps.Webhooks.CreateEndpoint(ctx, c, webhookout.EndpointInput{
		URL: req.Msg.GetUrl(), Description: req.Msg.GetDescription(),
		EventTypes: eventTypes(req.Msg.GetEventTypes()), Disabled: req.Msg.GetDisabled(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.CreateWebhookEndpointResponse{Endpoint: endpointToProto(ep), Secret: secret}), nil
}
