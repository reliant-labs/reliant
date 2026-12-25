package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/webhookout"
)

// UpdateWebhookEndpoint changes the fields the request sets.
func (s *Service) UpdateWebhookEndpoint(
	ctx context.Context,
	req *connect.Request[pb.UpdateWebhookEndpointRequest],
) (*connect.Response[pb.UpdateWebhookEndpointResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	var patch webhookout.EndpointPatch
	if req.Msg.Url != nil {
		patch.URL = req.Msg.Url
	}
	if req.Msg.Description != nil {
		patch.Description = req.Msg.Description
	}
	if req.Msg.Enabled != nil {
		patch.Enabled = req.Msg.Enabled
	}
	if f := req.Msg.GetEventTypes(); f != nil {
		types := eventTypes(f.GetEventTypes())
		patch.EventTypes = &types
	}
	ep, err := s.deps.Webhooks.UpdateEndpoint(ctx, c, req.Msg.GetEndpointId(), patch)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateWebhookEndpointResponse{Endpoint: endpointToProto(ep)}), nil
}
