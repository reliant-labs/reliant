package engine_webhook_endpoint

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// RotateWebhookEndpointSecret gives an endpoint a new signing secret,
// keeping the previous one for the overlap the request names (a day when
// unset).
func (s *Service) RotateWebhookEndpointSecret(
	ctx context.Context,
	req *connect.Request[pb.RotateWebhookEndpointSecretRequest],
) (*connect.Response[pb.RotateWebhookEndpointSecretResponse], error) {
	c, err := s.caller(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	var overlap *time.Duration
	if o := req.Msg.GetOverlap(); o != nil {
		if err := o.CheckValid(); err != nil {
			return nil, svcerr.InvalidArgument("overlap is not a valid duration")
		}
		d := o.AsDuration()
		overlap = &d
	}
	secret, until, err := s.deps.Webhooks.RotateSecret(ctx, c, req.Msg.GetEndpointId(), overlap)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.RotateWebhookEndpointSecretResponse{
		Secret: secret, PreviousExpireTime: timestamppb.New(until),
	}), nil
}
