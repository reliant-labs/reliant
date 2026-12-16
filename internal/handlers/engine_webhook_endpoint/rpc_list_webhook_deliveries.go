package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/webhookout"
)

// ListWebhookDeliveries lists an endpoint's deliveries, newest first, each
// with its latest attempts.
func (s *Service) ListWebhookDeliveries(
	ctx context.Context,
	req *connect.Request[pb.ListWebhookDeliveriesRequest],
) (*connect.Response[pb.ListWebhookDeliveriesResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	page, err := s.deps.Webhooks.ListDeliveries(ctx, c, req.Msg.GetEndpointId(), webhookout.DeliveryFilter{
		Status: deliveryStatusFromProto(req.Msg.GetStatus()), PageToken: req.Msg.GetPageToken(), PageSize: int(req.Msg.GetPageSize()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.ListWebhookDeliveriesResponse{NextPageToken: page.NextPageToken}
	for _, d := range page.Deliveries {
		out.Deliveries = append(out.Deliveries, deliveryToProto(d.WebhookDelivery, d.MessageID, d.Attempts))
	}
	return connect.NewResponse(out), nil
}
