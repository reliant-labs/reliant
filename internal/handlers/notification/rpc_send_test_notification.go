package notification

import (
	"context"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/notify"
)

// SendTestNotification sends the fixed test message to the caller, at the
// address their settings hold.
func (s *Service) SendTestNotification(
	ctx context.Context,
	req *connect.Request[pb.SendTestNotificationRequest],
) (*connect.Response[pb.SendTestNotificationResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	channel, err := channelOf(req.Msg.GetChannel())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	var sender interface {
		Send(ctx context.Context, to notify.Recipient, m notify.Message) error
	} = s.deps.Slack
	if channel == notify.ChannelPush {
		if !s.deps.Push.Available() {
			return nil, svcerr.Wrap(noPush())
		}
		sender = s.deps.Push
	}
	if !s.deps.Notifications.GetEnabled() {
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("this server is not sending notifications right now"))
	}
	saved, err := s.deps.Settings.GetNotificationChannelSettings(ctx, userID, string(channel))
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if saved == nil || !saved.Enabled {
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("turn these notifications on first"))
	}
	now := s.now().UTC()
	claimed, err := s.deps.Settings.ClaimNotificationTest(ctx, saved, now.Add(-testInterval), now)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if !claimed {
		return nil, svcerr.Wrap(svcerr.ResourceExhausted("a test was just sent; wait a few seconds"))
	}

	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	id := uuid.NewString()
	sendErr := sender.Send(sendCtx,
		notify.Recipient{UserID: userID, ConnectionID: saved.ConnectionID, Address: saved.Address},
		notify.TestMessage(id, s.deps.Notifications.GetAppUrl(), saved.ConnectionOrgID))
	if sendErr == nil {
		// It works again: what waits need not wait for the next try. Another
		// org's policy is not something a test can clear.
		if saved.Problem != "" && saved.Problem != string(notify.ProblemNotAllowed) {
			if err := s.deps.Settings.RecordNotificationProblem(ctx, saved, "", now, now); err != nil {
				s.deps.Logger.WarnContext(ctx, "could not clear a notification channel's problem", "user_id", userID, "error", err)
			}
		}
		return connect.NewResponse(&pb.SendTestNotificationResponse{Outcome: pb.NotificationOutcome_NOTIFICATION_OUTCOME_SENT}), nil
	}
	s.deps.Logger.WarnContext(ctx, "a test notification was not confirmed", "user_id", userID, "message_id", id, "error", sendErr)
	notSent, ok := notify.AsNotSent(sendErr)
	if !ok {
		return connect.NewResponse(&pb.SendTestNotificationResponse{Outcome: pb.NotificationOutcome_NOTIFICATION_OUTCOME_UNCERTAIN}), nil
	}
	return connect.NewResponse(&pb.SendTestNotificationResponse{
		Outcome: pb.NotificationOutcome_NOTIFICATION_OUTCOME_NOT_SENT, Problem: problems[notSent.Problem],
	}), nil
}
