package push

import (
	"context"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

// RegisterPushDevice stores the browser's subscription for the caller, bound
// to the sign-in it was made from.
func (s *Service) RegisterPushDevice(
	ctx context.Context,
	req *connect.Request[pb.RegisterPushDeviceRequest],
) (*connect.Response[pb.RegisterPushDeviceResponse], error) {
	userID, err := person(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	in := req.Msg
	switch key := s.deps.Sender.PublicKey(); {
	case key == "":
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("push notifications are not available on this server"))
	case in.GetVapidPublicKey() != key:
		return nil, svcerr.Wrap(svcerr.FailedPrecondition("the server's push key has changed; reload the page and turn notifications on again"))
	}
	if err := s.deps.Sender.Check(webpush.Subscription{Endpoint: in.GetEndpoint(), P256dh: in.GetP256Dh(), Auth: in.GetAuth()}); err != nil {
		return nil, svcerr.Wrap(svcerr.InvalidArgument(err.Error()))
	}
	label := cleanLabel(in.GetLabel())
	if label == "" {
		return nil, svcerr.Wrap(svcerr.InvalidArgument("label is empty"))
	}
	sessionHash, err := s.session(ctx, req.Header())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	d, err := s.deps.Devices.SavePushDevice(ctx, &core.PushDevice{
		ID: uuid.NewString(), UserID: userID, SessionIDHash: sessionHash,
		Endpoint: in.GetEndpoint(), P256dh: in.GetP256Dh(), Auth: in.GetAuth(),
		VAPIDPublicKey: in.GetVapidPublicKey(), Label: label, CreatedAt: s.now().UTC(),
	}, maxDevices)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if d == nil {
		return nil, svcerr.Wrap(svcerr.ResourceExhausted("you already get notifications on 20 devices; remove one first"))
	}
	// Push that is on and had nowhere to send need not wait for its next try.
	// Registering never turns it on.
	if err := s.deps.Settings.WakeNotificationChannel(ctx, userID, string(notify.ChannelPush), s.now().UTC()); err != nil {
		s.deps.Logger.WarnContext(ctx, "could not wake a person's push notifications", "user_id", userID, "error", err)
	}
	return connect.NewResponse(&pb.RegisterPushDeviceResponse{Device: toProto(d)}), nil
}

// cleanLabel is label on one line, without control characters.
func cleanLabel(label string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, label))
}
