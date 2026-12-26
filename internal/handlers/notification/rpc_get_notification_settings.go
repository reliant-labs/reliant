package notification

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/notify"
)

// GetNotificationSettings returns the caller's settings for every channel.
func (s *Service) GetNotificationSettings(
	ctx context.Context,
	req *connect.Request[pb.GetNotificationSettingsRequest],
) (*connect.Response[pb.GetNotificationSettingsResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	saved, err := s.deps.Settings.GetNotificationChannelSettings(ctx, userID, string(notify.ChannelSlack))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if saved == nil {
		saved = notify.DefaultSettings(userID, notify.ChannelSlack)
	}
	cs, err := s.slackConnections(ctx, userID, req.Msg.GetOrgId(), saved.ConnectionOrgID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetNotificationSettingsResponse{
		Sending:  s.deps.Notifications.GetEnabled(),
		Channels: []*pb.NotificationChannelState{slackState(saved, cs)},
	}), nil
}
