package notification

import (
	"context"
	"slices"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
)

// UpdateNotificationSettings stores the caller's settings for one channel.
func (s *Service) UpdateNotificationSettings(
	ctx context.Context,
	req *connect.Request[pb.UpdateNotificationSettingsRequest],
) (*connect.Response[pb.UpdateNotificationSettingsResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	in := req.Msg.GetSettings()
	channel, err := channelOf(in.GetChannel())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	next := settingsFromProto(userID, channel, in)
	if next.TimeZone == "" && !next.Enabled {
		next.TimeZone = "UTC"
	}
	if err := notify.CheckTimeZone(next.TimeZone); err != nil {
		return nil, svcerr.Wrap(svcerr.InvalidArgument("time_zone: " + err.Error()))
	}
	saved, err := s.deps.Settings.GetNotificationChannelSettings(ctx, userID, next.Channel)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if channel == notify.ChannelPush {
		return s.updatePush(ctx, next, saved)
	}
	savedOrg := ""
	if saved != nil {
		savedOrg = saved.ConnectionOrgID
	}

	var cs []*core.Connection
	if next.Enabled {
		if cs, err = s.slackConnections(ctx, userID, req.Msg.GetOrgId(), savedOrg); err != nil {
			return nil, svcerr.Wrap(err)
		}
		var chosen *core.Connection
		if i := slices.IndexFunc(cs, func(c *core.Connection) bool { return c.ID == in.GetConnectionId() }); i >= 0 {
			chosen = cs[i]
		}
		if err := s.connectSlack(ctx, next, saved, chosen); err != nil {
			return nil, svcerr.Wrap(err)
		}
	} else if saved != nil && saved.ConnectionID == in.GetConnectionId() {
		// Off needs no connection, so none is checked: only one that was is
		// kept, for when the channel is turned on again.
		next.ConnectionID, next.ConnectionOrgID, next.Address = saved.ConnectionID, saved.ConnectionOrgID, saved.Address
	}
	if err := s.deps.Settings.SaveNotificationChannelSettings(ctx, next, s.now().UTC()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	if !next.Enabled {
		// It is off, whatever becomes of listing what it could be on with.
		if cs, err = s.slackConnections(ctx, userID, req.Msg.GetOrgId(), savedOrg); err != nil {
			s.deps.Logger.WarnContext(ctx, "could not list a person's Slack connections", "user_id", userID, "error", err)
		}
	}
	return connect.NewResponse(&pb.UpdateNotificationSettingsResponse{Channel: slackState(next, cs)}), nil
}

// updatePush stores the person's push settings. Turning push on needs a device
// to send to; one that is on can still be changed after its last device went.
func (s *Service) updatePush(ctx context.Context, next, saved *core.NotificationChannel) (*connect.Response[pb.UpdateNotificationSettingsResponse], error) {
	if next.Enabled && !s.deps.Push.Available() {
		return nil, svcerr.Wrap(noPush())
	}
	hasDevice, err := s.deps.Push.HasDevice(ctx, next.UserID)
	if next.Enabled {
		if err != nil {
			return nil, svcerr.Wrap(err)
		}
		if !hasDevice && (saved == nil || !saved.Enabled) {
			return nil, svcerr.Wrap(svcerr.WithReason(
				svcerr.FailedPrecondition("turn push notifications on for a device first"), string(notify.ProblemNotConnected)))
		}
	}
	if err := s.deps.Settings.SaveNotificationChannelSettings(ctx, next, s.now().UTC()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateNotificationSettingsResponse{Channel: pushState(next, hasDevice)}), nil
}
