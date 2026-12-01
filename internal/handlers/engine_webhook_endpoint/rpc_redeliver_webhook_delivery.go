package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/webhookout/delivery"
)

// RedeliverWebhookDelivery sends a settled delivery again, under its own
// webhook-id.
func (s *Service) RedeliverWebhookDelivery(
	ctx context.Context,
	req *connect.Request[pb.RedeliverWebhookDeliveryRequest],
) (*connect.Response[pb.RedeliverWebhookDeliveryResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	d, err := s.deps.Webhooks.Redeliver(ctx, c, req.Msg.GetDeliveryId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.RedeliverWebhookDeliveryResponse{
		Delivery: deliveryToProto(d, delivery.MessageID(d.ID), nil),
	}), nil
}
