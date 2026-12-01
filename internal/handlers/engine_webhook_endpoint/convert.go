package engine_webhook_endpoint

import (
	"context"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/webhookout"
)

// caller is who acts and in which org: the request's user, and the org
// Orgs.ActingOrg resolves from the request's org_id (a key's own org; a
// different one is refused there). An org that cannot be resolved is "",
// which webhookout refuses.
func (s *Service) caller(ctx context.Context, requested string) (webhookout.Caller, error) {
	userID := auth.MustGetUserID(ctx)
	org, err := s.deps.Orgs.ActingOrg(ctx, userID, requested)
	if err != nil {
		return webhookout.Caller{}, err
	}
	return webhookout.Caller{UserID: userID, OrgID: org}, nil
}

func eventTypes(in []string) []core.RunLogEventType {
	out := make([]core.RunLogEventType, len(in))
	for i, t := range in {
		out[i] = core.RunLogEventType(t)
	}
	return out
}

func endpointToProto(e *core.WebhookEndpoint) *pb.WebhookEndpoint {
	out := &pb.WebhookEndpoint{
		Id: e.ID, Url: e.URL, Description: e.Description, Enabled: e.Enabled,
		CreateTime: timestamppb.New(e.CreatedAt), UpdateTime: timestamppb.New(e.UpdatedAt),
	}
	for _, t := range e.EventTypes {
		out.EventTypes = append(out.EventTypes, string(t))
	}
	switch e.DisabledReason {
	case core.WebhookDisabledByUser:
		out.DisabledReason = pb.WebhookEndpointDisabledReason_WEBHOOK_ENDPOINT_DISABLED_REASON_USER
	case core.WebhookDisabledFailing:
		out.DisabledReason = pb.WebhookEndpointDisabledReason_WEBHOOK_ENDPOINT_DISABLED_REASON_FAILING
	}
	if e.DisabledAt != nil {
		out.DisableTime = timestamppb.New(*e.DisabledAt)
	}
	if e.FailingSince != nil {
		out.FailingSince = timestamppb.New(*e.FailingSince)
	}
	return out
}

func deliveryStatusToProto(s core.WebhookDeliveryStatus) pb.WebhookDeliveryStatus {
	switch s {
	case core.WebhookDeliveryPending:
		return pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_PENDING
	case core.WebhookDeliverySucceeded:
		return pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_SUCCEEDED
	case core.WebhookDeliveryFailed:
		return pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_FAILED
	}
	return pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_UNSPECIFIED
}

func deliveryStatusFromProto(s pb.WebhookDeliveryStatus) core.WebhookDeliveryStatus {
	switch s {
	case pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_PENDING:
		return core.WebhookDeliveryPending
	case pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_SUCCEEDED:
		return core.WebhookDeliverySucceeded
	case pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_FAILED:
		return core.WebhookDeliveryFailed
	}
	return ""
}

func deliveryToProto(d *core.WebhookDelivery, messageID string, attempts []core.WebhookDeliveryAttempt) *pb.WebhookDelivery {
	out := &pb.WebhookDelivery{
		Id: d.ID, EndpointId: d.EndpointID, RunId: d.RunID, Seq: d.Seq, EventType: string(d.EventType),
		Status: deliveryStatusToProto(d.Status), MessageId: messageID, AttemptCount: int32(d.Attempts), //nolint:gosec // attempts per delivery are bounded by the retry window (~80)
		CreateTime: timestamppb.New(d.CreatedAt),
	}
	if d.CompletedAt != nil {
		out.CompleteTime = timestamppb.New(*d.CompletedAt)
	}
	for _, a := range attempts {
		pa := &pb.WebhookDeliveryAttempt{
			Attempt: int32(a.Attempt), AttemptTime: timestamppb.New(a.AttemptedAt), //nolint:gosec // bounded as above
			LatencyMs: int32(a.LatencyMs), Error: a.Error, Succeeded: a.Succeeded, //nolint:gosec // one attempt's latency is bounded by its 15s timeout
		}
		if a.StatusCode != nil {
			code := int32(*a.StatusCode) //nolint:gosec // an HTTP status code
			pa.StatusCode = &code
		}
		out.Attempts = append(out.Attempts, pa)
	}
	return out
}
