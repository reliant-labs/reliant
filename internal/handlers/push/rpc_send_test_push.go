package push

import (
	"context"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

const (
	testTitle = "Notifications from Reliant are working"
	testPath  = "/inbox"
)

// SendTestPush sends the fixed test notification to one of the caller's
// devices.
func (s *Service) SendTestPush(
	ctx context.Context,
	req *connect.Request[pb.SendTestPushRequest],
) (*connect.Response[pb.SendTestPushResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if s.deps.Sender.PublicKey() == "" {
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("push notifications are not available on this server"))
	}
	if !s.deps.Notifications.GetEnabled() {
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("this server is not sending notifications right now"))
	}
	now := s.now().UTC()
	d, found, err := s.deps.Devices.ClaimPushTest(ctx, userID, req.Msg.GetDeviceId(), now.Add(-testInterval), now)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if !found {
		return nil, svcerr.Wrap(svcerr.NotFound("device"))
	}
	if d == nil {
		return nil, svcerr.Wrap(svcerr.ResourceExhausted("a test was just sent to this device; wait a few seconds"))
	}
	r := s.deps.Channel.SendToDevice(ctx, d, notify.Message{ID: uuid.NewString(), Reason: notify.ReasonTest, Title: testTitle, Path: testPath})
	out := pb.PushOutcome_PUSH_OUTCOME_FAILED
	switch r.Status {
	case webpush.Accepted:
		out = pb.PushOutcome_PUSH_OUTCOME_ACCEPTED
	case webpush.Gone:
		out = pb.PushOutcome_PUSH_OUTCOME_GONE
	}
	return connect.NewResponse(&pb.SendTestPushResponse{Outcome: out}), nil
}
