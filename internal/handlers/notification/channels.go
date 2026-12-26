package notification

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
)

// channelOf is the channel a request names. Push is one also on a server that
// cannot send it, where it can only be turned off.
func channelOf(c pb.NotificationChannel) (notify.ChannelName, error) {
	switch c {
	case pb.NotificationChannel_NOTIFICATION_CHANNEL_SLACK:
		return notify.ChannelSlack, nil
	case pb.NotificationChannel_NOTIFICATION_CHANNEL_PUSH:
		return notify.ChannelPush, nil
	}
	return "", svcerr.InvalidArgument("this server has no such notification channel")
}

// noPush is the refusal of push on a server with no key to send it with.
func noPush() error {
	return svcerr.FailedPrecondition("push notifications are not available on this server")
}

// saved is the person's settings for channel, the defaults when they never
// saved any.
func (s *Service) saved(ctx context.Context, userID string, channel notify.ChannelName) (*core.NotificationChannel, error) {
	c, err := s.deps.Settings.GetNotificationChannelSettings(ctx, userID, string(channel))
	if c == nil && err == nil {
		c = notify.DefaultSettings(userID, channel)
	}
	return c, err
}
