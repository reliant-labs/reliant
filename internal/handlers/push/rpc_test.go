// Copyright (c) 2026 Reliant Labs
package push_test

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/session"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/push"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

var at = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func as(user string, credential auth.Credential) context.Context {
	return auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, user), credential)
}

func person() context.Context { return as("user-1", auth.CredentialSession) }

type fakes struct {
	devices  *push.MockDevices
	sender   *push.MockSender
	channel  *push.MockChannel
	sessions *push.MockSessions
	settings *push.MockSettings
	config   *configv1.NotificationsConfig
}

func newService(t *testing.T) (*push.Service, fakes) {
	t.Helper()
	f := fakes{
		devices: &push.MockDevices{
			SavePushDeviceFunc: func(_ context.Context, d *core.PushDevice, _ int) (*core.PushDevice, error) { return d, nil },
		},
		sender: &push.MockSender{
			PublicKeyFunc: func() string { return "server-key" },
			CheckFunc:     func(webpush.Subscription) error { return nil },
		},
		channel:  &push.MockChannel{},
		sessions: &push.MockSessions{},
		settings: &push.MockSettings{},
		config:   &configv1.NotificationsConfig{Enabled: true},
	}
	return push.NewTestPush(t, push.WithPushDeps(push.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{},
		Devices: f.devices, Sender: f.sender, Channel: f.channel, Sessions: f.sessions,
		Settings: f.settings, Notifications: f.config,
		Now: func() time.Time { return at },
	})), f
}

func registration() *pb.RegisterPushDeviceRequest {
	return &pb.RegisterPushDeviceRequest{
		Endpoint: "https://push.example/secret", P256Dh: "p", Auth: "a", VapidPublicKey: "server-key", Label: "Chrome on\n Android ",
	}
}

// A device is where a person's notifications go: a credential an agent or a
// script can hold may not touch one, and no store or push service is reached.
func TestOnlyAPerson(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]context.Context{
		"nobody":       context.Background(),
		"access token": as("user-1", auth.CredentialAccessToken),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, f := newService(t)
			_, list := svc.ListPushDevices(ctx, connect.NewRequest(&pb.ListPushDevicesRequest{}))
			_, register := svc.RegisterPushDevice(ctx, connect.NewRequest(registration()))
			_, remove := svc.RemovePushDevice(ctx, connect.NewRequest(&pb.RemovePushDeviceRequest{DeviceId: "d1"}))
			_, test := svc.SendTestPush(ctx, connect.NewRequest(&pb.SendTestPushRequest{DeviceId: "d1"}))
			for rpc, err := range map[string]error{"list": list, "register": register, "remove": remove, "test": test} {
				require.Error(t, err, rpc)
				require.Contains(t, []connect.Code{connect.CodePermissionDenied, connect.CodeUnauthenticated}, svcerr.Code(err), rpc)
			}
			for _, m := range []string{"SavePushDevice", "ListPushDevices", "RemovePushDevice", "ClaimPushTest"} {
				require.Zero(t, f.devices.CallCount(m), m)
			}
			require.Zero(t, f.channel.CallCount("SendToDevice"))
		})
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	f.devices.ListPushDevicesFunc = func(_ context.Context, user, key string) ([]*core.PushDevice, error) {
		require.Equal(t, "user-1", user)
		require.Equal(t, "server-key", key)
		return []*core.PushDevice{{ID: "d1", Label: "Safari on iPhone", CreatedAt: at, LastSentAt: &at, Endpoint: "secret"}}, nil
	}
	resp, err := svc.ListPushDevices(person(), connect.NewRequest(&pb.ListPushDevicesRequest{}))
	require.NoError(t, err)
	require.True(t, resp.Msg.GetAvailable())
	require.Equal(t, "server-key", resp.Msg.GetVapidPublicKey())
	require.Len(t, resp.Msg.GetDevices(), 1)
	require.Equal(t, "Safari on iPhone", resp.Msg.GetDevices()[0].GetLabel())
	require.NotContains(t, resp.Msg.String(), "secret")
}

// With no key the app is told so, and nothing is stored or sent.
func TestUnavailable(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	f.sender.PublicKeyFunc = func() string { return "" }
	resp, err := svc.ListPushDevices(person(), connect.NewRequest(&pb.ListPushDevicesRequest{}))
	require.NoError(t, err)
	require.False(t, resp.Msg.GetAvailable())
	_, err = svc.RegisterPushDevice(person(), connect.NewRequest(registration()))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	_, err = svc.SendTestPush(person(), connect.NewRequest(&pb.SendTestPushRequest{DeviceId: "d1"}))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	require.Zero(t, f.devices.CallCount("SavePushDevice")+f.devices.CallCount("ClaimPushTest"))
}

func TestRegister(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	resp, err := svc.RegisterPushDevice(person(), connect.NewRequest(registration()))
	require.NoError(t, err)
	saved := f.devices.SavePushDeviceCalls()[0]
	require.Equal(t, 20, saved.Limit)
	require.Equal(t, "user-1", saved.D.UserID)
	require.Equal(t, "https://push.example/secret", saved.D.Endpoint)
	require.Nil(t, saved.D.SessionIDHash, "a bearer has no server-side session")
	require.Equal(t, "Chrome on Android", resp.Msg.GetDevice().GetLabel())
	require.Equal(t, saved.D.ID, resp.Msg.GetDevice().GetId())
}

func TestRegister_Refusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*pb.RegisterPushDeviceRequest, fakes)
		want   connect.Code
	}{
		"another server key": {func(r *pb.RegisterPushDeviceRequest, _ fakes) { r.VapidPublicKey = "old" }, connect.CodeFailedPrecondition},
		"unusable subscription": {func(_ *pb.RegisterPushDeviceRequest, f fakes) {
			f.sender.CheckFunc = func(webpush.Subscription) error { return errors.New("webpush: the endpoint is not a plain https URL") }
		}, connect.CodeInvalidArgument},
		"blank label": {func(r *pb.RegisterPushDeviceRequest, _ fakes) { r.Label = " \n" }, connect.CodeInvalidArgument},
		"too many devices": {func(_ *pb.RegisterPushDeviceRequest, f fakes) {
			f.devices.SavePushDeviceFunc = func(context.Context, *core.PushDevice, int) (*core.PushDevice, error) { return nil, nil }
		}, connect.CodeResourceExhausted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, f := newService(t)
			req := registration()
			tc.change(req, f)
			_, err := svc.RegisterPushDevice(person(), connect.NewRequest(req))
			require.Equal(t, tc.want, svcerr.Code(err))
		})
	}
}

// A browser signed in with a server-side session has its device bound to that
// session, so signing out anywhere ends it. A session that cannot be read
// refuses: an unbound device would outlive the sign-out.
func TestRegister_BoundToTheSignIn(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	id, err := session.NewID()
	require.NoError(t, err)
	call := func() error {
		req := connect.NewRequest(registration())
		req.Header().Set("Cookie", auth.SecureSessionCookieName+"="+id)
		_, err := svc.RegisterPushDevice(person(), req)
		return err
	}
	f.sessions.InfoFunc = func(_ context.Context, got string) (session.Info, error) {
		require.Equal(t, id, got)
		return session.Info{Handle: hex.EncodeToString([]byte("lookup-hash"))}, nil
	}
	require.NoError(t, call())
	require.Equal(t, []byte("lookup-hash"), f.devices.SavePushDeviceCalls()[0].D.SessionIDHash)

	f.sessions.InfoFunc = func(context.Context, string) (session.Info, error) { return session.Info{}, session.ErrNoSession }
	require.Equal(t, connect.CodeUnauthenticated, svcerr.Code(call()))
	f.sessions.InfoFunc = func(context.Context, string) (session.Info, error) { return session.Info{}, errors.New("db down") }
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(call()))
	require.Equal(t, 1, f.devices.CallCount("SavePushDevice"))
}

func TestRemove(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	f.devices.RemovePushDeviceFunc = func(context.Context, string, string) error { return nil }
	_, err := svc.RemovePushDevice(person(), connect.NewRequest(&pb.RemovePushDeviceRequest{DeviceId: "d1"}))
	require.NoError(t, err)
	call := f.devices.RemovePushDeviceCalls()[0]
	require.Equal(t, "user-1", call.UserID)
	require.Equal(t, "d1", call.ID)
}

func TestSendTest(t *testing.T) {
	t.Parallel()
	for status, want := range map[webpush.Status]pb.PushOutcome{
		webpush.Accepted:    pb.PushOutcome_PUSH_OUTCOME_ACCEPTED,
		webpush.Gone:        pb.PushOutcome_PUSH_OUTCOME_GONE,
		webpush.RateLimited: pb.PushOutcome_PUSH_OUTCOME_FAILED,
		webpush.Uncertain:   pb.PushOutcome_PUSH_OUTCOME_FAILED,
	} {
		svc, f := newService(t)
		f.devices.ClaimPushTestFunc = func(_ context.Context, user, id string, since, now time.Time) (*core.PushDevice, bool, error) {
			require.Equal(t, "user-1", user)
			require.Equal(t, 5*time.Second, now.Sub(since))
			return &core.PushDevice{ID: id}, true, nil
		}
		f.channel.SendToDeviceFunc = func(_ context.Context, d *core.PushDevice, m notify.Message) webpush.Result {
			require.Equal(t, "d1", d.ID)
			require.Equal(t, notify.ReasonTest, m.Reason)
			require.Equal(t, "/inbox", m.Path)
			require.LessOrEqual(t, len(m.Title), notify.MaxTitle)
			return webpush.Result{Status: status}
		}
		resp, err := svc.SendTestPush(person(), connect.NewRequest(&pb.SendTestPushRequest{DeviceId: "d1"}))
		require.NoError(t, err)
		require.Equal(t, want, resp.Msg.GetOutcome(), status)
	}
}

// The switch that stops all notifications stops a test too.
func TestSendTest_SendingIsStopped(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	f.config.Enabled = false
	_, err := svc.SendTestPush(person(), connect.NewRequest(&pb.SendTestPushRequest{DeviceId: "d1"}))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	require.Zero(t, f.devices.CallCount("ClaimPushTest")+f.channel.CallCount("SendToDevice"))
}

// A new device is where push that had none can send again; a failure to say so
// costs a wait, not the device.
func TestRegister_WakesPush(t *testing.T) {
	t.Parallel()
	svc, f := newService(t)
	f.settings.WakeNotificationChannelFunc = func(_ context.Context, user, channel string, now time.Time) error {
		require.Equal(t, "user-1", user)
		require.Equal(t, string(notify.ChannelPush), channel)
		require.Equal(t, at, now)
		return errors.New("down")
	}
	_, err := svc.RegisterPushDevice(person(), connect.NewRequest(registration()))
	require.NoError(t, err)
	require.Equal(t, 1, f.settings.CallCount("WakeNotificationChannel"))
}

func TestSendTest_NotTheirsOrTooSoon(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		found bool
		want  connect.Code
	}{
		"not theirs": {false, connect.CodeNotFound},
		"too soon":   {true, connect.CodeResourceExhausted},
	} {
		svc, f := newService(t)
		f.devices.ClaimPushTestFunc = func(context.Context, string, string, time.Time, time.Time) (*core.PushDevice, bool, error) {
			return nil, tc.found, nil
		}
		_, err := svc.SendTestPush(person(), connect.NewRequest(&pb.SendTestPushRequest{DeviceId: "d1"}))
		require.Equal(t, tc.want, svcerr.Code(err), name)
		require.Zero(t, f.channel.CallCount("SendToDevice"), name)
	}
}
