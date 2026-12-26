package notification

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
)

var deliveries = map[pb.NotificationDelivery]core.NotificationDelivery{
	pb.NotificationDelivery_NOTIFICATION_DELIVERY_OFF:    core.NotificationOff,
	pb.NotificationDelivery_NOTIFICATION_DELIVERY_NOW:    core.NotificationNow,
	pb.NotificationDelivery_NOTIFICATION_DELIVERY_DIGEST: core.NotificationDigest,
}

var problems = map[notify.Problem]pb.NotificationProblem{
	"":                           pb.NotificationProblem_NOTIFICATION_PROBLEM_UNSPECIFIED,
	notify.ProblemNotConnected:   pb.NotificationProblem_NOTIFICATION_PROBLEM_NOT_CONNECTED,
	notify.ProblemNeedsReconnect: pb.NotificationProblem_NOTIFICATION_PROBLEM_NEEDS_RECONNECT,
	notify.ProblemNoAddress:      pb.NotificationProblem_NOTIFICATION_PROBLEM_NO_ADDRESS,
	notify.ProblemNotAllowed:     pb.NotificationProblem_NOTIFICATION_PROBLEM_NOT_ALLOWED,
	notify.ProblemRateLimited:    pb.NotificationProblem_NOTIFICATION_PROBLEM_RATE_LIMITED,
	notify.ProblemUnavailable:    pb.NotificationProblem_NOTIFICATION_PROBLEM_UNAVAILABLE,
	notify.ProblemRejected:       pb.NotificationProblem_NOTIFICATION_PROBLEM_REJECTED,
}

func deliveryToProto(d core.NotificationDelivery) pb.NotificationDelivery {
	for wire, stored := range deliveries {
		if stored == d {
			return wire
		}
	}
	return pb.NotificationDelivery_NOTIFICATION_DELIVERY_OFF
}

// settingsFromProto is what the person chose, without what the server works out:
// the connection and the address.
func settingsFromProto(userID string, channel notify.ChannelName, in *pb.NotificationSettings) *core.NotificationChannel {
	return &core.NotificationChannel{
		UserID: userID, Channel: string(channel), Enabled: in.GetEnabled(),
		Blocked: deliveries[in.GetBlocked()], NeedsYou: deliveries[in.GetNeedsYou()],
		Automations: deliveries[in.GetAutomations()], Notices: deliveries[in.GetNotices()],
		TimeZone: in.GetTimeZone(), QuietEnabled: in.GetQuietHoursEnabled(),
		QuietStart: int(in.GetQuietStartMinute()), QuietEnd: int(in.GetQuietEndMinute()),
		QuietAllowBlocked: in.GetQuietAllowBlocked(), DigestMinute: int(in.GetDigestMinute()),
		IncludeTitles: in.GetIncludeChatTitles(),
	}
}

func settingsToProto(channel pb.NotificationChannel, c *core.NotificationChannel) *pb.NotificationSettings {
	return &pb.NotificationSettings{
		Channel: channel, Enabled: c.Enabled, ConnectionId: c.ConnectionID,
		Blocked: deliveryToProto(c.Blocked), NeedsYou: deliveryToProto(c.NeedsYou),
		Automations: deliveryToProto(c.Automations), Notices: deliveryToProto(c.Notices),
		TimeZone: c.TimeZone, QuietHoursEnabled: c.QuietEnabled,
		QuietStartMinute: int32(c.QuietStart), QuietEndMinute: int32(c.QuietEnd), QuietAllowBlocked: c.QuietAllowBlocked,
		DigestMinute: int32(c.DigestMinute), IncludeChatTitles: c.IncludeTitles,
	}
}

// showProblem puts on out why the channel cannot send: now, found just now, else
// what its last message met.
func showProblem(out *pb.NotificationChannelState, c *core.NotificationChannel, now notify.Problem) {
	if !c.Enabled {
		return
	}
	if now != "" {
		out.Problem = problems[now]
		return
	}
	out.Problem = problems[notify.Problem(c.Problem)]
	if c.Problem != "" && c.ProblemAt != nil {
		out.ProblemAt = timestamppb.New(*c.ProblemAt)
	}
}

// pushState is the person's push channel as settings shows it. The devices
// themselves are PushService's.
func pushState(c *core.NotificationChannel, hasDevice bool) *pb.NotificationChannelState {
	out := &pb.NotificationChannelState{Settings: settingsToProto(pb.NotificationChannel_NOTIFICATION_CHANNEL_PUSH, c)}
	if !hasDevice {
		showProblem(out, c, notify.ProblemNotConnected)
		return out
	}
	showProblem(out, c, "")
	return out
}

// slackState is the person's Slack channel as settings shows it. cs are the
// connections they may use: a saved one that is not among them is a problem at
// once, not at the next message.
func slackState(c *core.NotificationChannel, cs []*core.Connection) *pb.NotificationChannelState {
	out := &pb.NotificationChannelState{Settings: settingsToProto(pb.NotificationChannel_NOTIFICATION_CHANNEL_SLACK, c)}
	saved := notify.ProblemNotConnected
	for _, conn := range cs {
		wire := &pb.NotificationConnection{Id: conn.ID, Name: conn.Name, NeedsReconnect: conn.Status != core.ConnectionStatusActive}
		if conn.AccountLabel != nil {
			wire.AccountLabel = *conn.AccountLabel
		}
		if owner := conn.Owner(); owner.Kind == core.ConnectionOwnerOrg {
			wire.OrgId = owner.ID
		}
		out.Connections = append(out.Connections, wire)
		if conn.ID == c.ConnectionID {
			saved = ""
			if wire.NeedsReconnect {
				saved = notify.ProblemNeedsReconnect
			}
		}
	}
	showProblem(out, c, saved)
	return out
}
