package notification_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/notification"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// world is the service over a real settings table, with one Slack workspace of
// ada's own and one of org-1, which she is in.
type world struct {
	t     *testing.T
	env   *storetest.Env
	now   time.Time
	cfg   *configv1.NotificationsConfig
	conns *notification.MockConnections
	slack *notification.MockSlack
	push  *notification.MockPush
	// hasKey is whether the server can send push, and devices how many she has.
	hasKey  bool
	devices int
	pushed  []notify.Message
	mine    *core.Connection
	orgs    *core.Connection
	// left is an org she is no longer in.
	left  string
	sent  []notify.Recipient
	texts []notify.Message
	// addresses are the emails looked up, and sendErr is Slack's answer.
	addresses []string
	sendErr   error
	svc       *notification.Service
}

func newWorld(t *testing.T) *world {
	t.Helper()
	org, sender := "org-1", "U0BOB"
	w := &world{
		t: t, env: storetest.New(t), now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
		cfg:  &configv1.NotificationsConfig{Enabled: true, AppUrl: "https://app.example.test"},
		mine: &core.Connection{ID: "mine", OwnerKind: core.ConnectionOwnerUser, UserID: "ada", Name: "Ada's", Status: core.ConnectionStatusActive},
		orgs: &core.Connection{ID: "orgs", OwnerKind: core.ConnectionOwnerOrg, UserID: "bob", OrgID: &org, Name: "Acme", SenderID: &sender, Status: core.ConnectionStatusActive},
	}
	w.conns = &notification.MockConnections{
		ListFunc: func(_ context.Context, userID, integration string) ([]*core.Connection, error) {
			assert.Equal(t, "ada", userID)
			assert.Equal(t, "slack", integration)
			return []*core.Connection{w.mine}, nil
		},
		ListOrgFunc: func(_ context.Context, userID, orgID, _ string) ([]*core.Connection, error) {
			assert.Equal(t, "ada", userID)
			if orgID != "org-1" || w.left == orgID {
				return nil, &connections.Error{Code: connections.CodePermissionDenied}
			}
			return []*core.Connection{w.orgs}, nil
		},
	}
	w.slack = &notification.MockSlack{
		AddressFunc: func(_ context.Context, userID, email string, _ *core.Connection) (string, error) {
			assert.Equal(t, "ada", userID)
			w.addresses = append(w.addresses, email)
			return "U0ADA", nil
		},
		SendFunc: func(_ context.Context, to notify.Recipient, m notify.Message) error {
			w.sent, w.texts = append(w.sent, to), append(w.texts, m)
			return w.sendErr
		},
	}
	w.push = &notification.MockPush{
		AvailableFunc: func() bool { return w.hasKey },
		HasDeviceFunc: func(_ context.Context, userID string) (bool, error) {
			assert.Equal(t, "ada", userID)
			return w.hasKey && w.devices > 0, nil
		},
		SendFunc: func(_ context.Context, to notify.Recipient, m notify.Message) error {
			assert.Equal(t, "ada", to.UserID)
			w.pushed = append(w.pushed, m)
			return w.sendErr
		},
	}
	w.svc = notification.NewTestNotification(t, notification.WithNotificationDeps(notification.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(), Settings: store.NewNotificationChannelExtStore(w.env.ORM),
		Connections: w.conns, Slack: w.slack, Push: w.push, Notifications: w.cfg, Now: func() time.Time { return w.now },
	}))
	return w
}

func ada() context.Context {
	return auth.WithCredential(auth.WithUser(context.Background(), "ada", "user", "ada@example.test"), auth.CredentialSession)
}

func (w *world) get(orgID string) (*pb.GetNotificationSettingsResponse, error) {
	res, err := w.svc.GetNotificationSettings(ada(), connect.NewRequest(&pb.GetNotificationSettingsRequest{OrgId: orgID}))
	if err != nil {
		return nil, err
	}
	require.Len(w.t, res.Msg.GetChannels(), 1)
	return res.Msg, nil
}

func (w *world) state(orgID string) *pb.NotificationChannelState {
	w.t.Helper()
	res, err := w.get(orgID)
	require.NoError(w.t, err)
	return res.GetChannels()[0]
}

func wanted(connection string) *pb.NotificationSettings {
	return &pb.NotificationSettings{
		Channel: pb.NotificationChannel_NOTIFICATION_CHANNEL_SLACK, Enabled: true, ConnectionId: connection,
		Blocked: pb.NotificationDelivery_NOTIFICATION_DELIVERY_NOW, NeedsYou: pb.NotificationDelivery_NOTIFICATION_DELIVERY_DIGEST,
		Automations: pb.NotificationDelivery_NOTIFICATION_DELIVERY_OFF, Notices: pb.NotificationDelivery_NOTIFICATION_DELIVERY_OFF,
		TimeZone: "Europe/Berlin", QuietHoursEnabled: true, QuietStartMinute: 1320, QuietEndMinute: 480, QuietAllowBlocked: true,
		DigestMinute: 540, IncludeChatTitles: true,
	}
}

func (w *world) update(s *pb.NotificationSettings, orgID string) (*pb.NotificationChannelState, error) {
	res, err := w.svc.UpdateNotificationSettings(ada(), connect.NewRequest(&pb.UpdateNotificationSettingsRequest{Settings: s, OrgId: orgID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetChannel(), nil
}

func (w *world) on(connection, orgID string) {
	w.t.Helper()
	_, err := w.update(wanted(connection), orgID)
	require.NoError(w.t, err)
}

func (w *world) stored() *core.NotificationChannel {
	w.t.Helper()
	s, err := store.GetNotificationChannelSettings(w.t.Context(), w.env.ORM, "ada", "slack")
	require.NoError(w.t, err)
	return s
}

func (w *world) test() (*pb.SendTestNotificationResponse, error) {
	res, err := w.svc.SendTestNotification(ada(), connect.NewRequest(&pb.SendTestNotificationRequest{Channel: pb.NotificationChannel_NOTIFICATION_CHANNEL_SLACK}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func TestOnlyAPersonSignedInToTheApp(t *testing.T) {
	w := newWorld(t)
	for name, tc := range map[string]struct {
		ctx  context.Context
		want connect.Code
	}{
		"an agent's token": {auth.WithCredential(auth.WithUser(context.Background(), "ada", "user", "ada@example.test"), auth.CredentialAccessToken), connect.CodePermissionDenied},
		"nobody":           {auth.WithCredential(context.Background(), auth.CredentialSession), connect.CodeUnauthenticated},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := w.svc.GetNotificationSettings(tc.ctx, connect.NewRequest(&pb.GetNotificationSettingsRequest{}))
			assert.Equal(t, tc.want, svcerr.Code(err))
			_, err = w.svc.UpdateNotificationSettings(tc.ctx, connect.NewRequest(&pb.UpdateNotificationSettingsRequest{Settings: wanted("mine")}))
			assert.Equal(t, tc.want, svcerr.Code(err))
			_, err = w.svc.SendTestNotification(tc.ctx, connect.NewRequest(&pb.SendTestNotificationRequest{Channel: pb.NotificationChannel_NOTIFICATION_CHANNEL_SLACK}))
			assert.Equal(t, tc.want, svcerr.Code(err))
		})
	}
	assert.Nil(t, w.stored())
	assert.Empty(t, w.sent)
}

func TestGet_NeverSaved(t *testing.T) {
	w := newWorld(t)
	res, err := w.get("org-1")
	require.NoError(t, err)
	assert.True(t, res.GetSending())
	got := res.GetChannels()[0]
	s := got.GetSettings()
	assert.False(t, s.GetEnabled(), "off until they turn it on")
	assert.False(t, s.GetIncludeChatTitles(), "titles stay out until they ask")
	assert.Empty(t, s.GetTimeZone(), "the client knows it")
	assert.Equal(t, pb.NotificationDelivery_NOTIFICATION_DELIVERY_NOW, s.GetBlocked())
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_UNSPECIFIED, got.GetProblem())
	require.Len(t, got.GetConnections(), 2)
	assert.Equal(t, "mine", got.GetConnections()[0].GetId())
	assert.Empty(t, got.GetConnections()[0].GetOrgId())
	assert.Equal(t, "org-1", got.GetConnections()[1].GetOrgId())
	assert.Nil(t, w.stored(), "reading stores nothing")

	w.cfg.Enabled = false
	res, err = w.get("")
	require.NoError(t, err)
	assert.False(t, res.GetSending())
	_, err = w.get("org-2")
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "an org she is not in: %v", err)
}

func TestUpdate_StoresWhatWasChosen(t *testing.T) {
	w := newWorld(t)
	want := wanted("orgs")
	got, err := w.update(want, "org-1")
	require.NoError(t, err)
	assert.True(t, proto.Equal(want, got.GetSettings()), "want %v", want)
	assert.True(t, proto.Equal(want, w.state("").GetSettings()), "want %v", want)

	s := w.stored()
	assert.Equal(t, "U0ADA", s.Address)
	assert.Equal(t, "org-1", s.ConnectionOrgID)
	assert.Equal(t, []string{"ada@example.test"}, w.addresses, "looked up by the email she signed in with")

	// Another setting needs no new look-up, so it can change while Slack is down.
	want.DigestMinute = 600
	_, err = w.update(want, "org-1")
	require.NoError(t, err)
	assert.Len(t, w.addresses, 1)
	assert.Equal(t, "U0ADA", w.stored().Address)
}

func TestUpdate_AReconnectedConnectionMayNameSomebodyElse(t *testing.T) {
	w := newWorld(t)
	first := "U0ADA"
	w.mine.SenderID = &first
	w.on("mine", "")
	w.on("mine", "")
	assert.Len(t, w.addresses, 2, "asked each time: the answer is the connection's own")
}

func TestUpdate_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(w *world, s *pb.NotificationSettings)
		org    string
		want   connect.Code
		reason notify.Problem
	}{
		"a connection of somebody else": {func(_ *world, s *pb.NotificationSettings) { s.ConnectionId = "bobs" }, "org-1", connect.CodeFailedPrecondition, notify.ProblemNotConnected},
		"no connection":                 {func(_ *world, s *pb.NotificationSettings) { s.ConnectionId = "" }, "", connect.CodeFailedPrecondition, notify.ProblemNotConnected},
		"an org's, the org not named":   {func(*world, *pb.NotificationSettings) {}, "", connect.CodeFailedPrecondition, notify.ProblemNotConnected},
		"an org she left":               {func(w *world, _ *pb.NotificationSettings) { w.left = "org-1" }, "org-1", connect.CodePermissionDenied, ""},
		"a connection to sign in to":    {func(w *world, _ *pb.NotificationSettings) { w.orgs.Status = core.ConnectionStatusNeedsReauth }, "org-1", connect.CodeFailedPrecondition, notify.ProblemNeedsReconnect},
		"nobody in Slack has her email": {func(w *world, _ *pb.NotificationSettings) {
			w.slack.AddressFunc = func(context.Context, string, string, *core.Connection) (string, error) {
				return "", &notify.NotSent{Problem: notify.ProblemNoAddress}
			}
		}, "org-1", connect.CodeFailedPrecondition, notify.ProblemNoAddress},
		"Slack is down": {func(w *world, _ *pb.NotificationSettings) {
			w.slack.AddressFunc = func(context.Context, string, string, *core.Connection) (string, error) {
				return "", errors.New("no answer")
			}
		}, "org-1", connect.CodeUnavailable, ""},
		"an unknown time zone":  {func(_ *world, s *pb.NotificationSettings) { s.TimeZone = "Mars/Olympus" }, "org-1", connect.CodeInvalidArgument, ""},
		"the server's own zone": {func(_ *world, s *pb.NotificationSettings) { s.TimeZone = "Local" }, "org-1", connect.CodeInvalidArgument, ""},
		"no time zone":          {func(_ *world, s *pb.NotificationSettings) { s.TimeZone = "" }, "org-1", connect.CodeInvalidArgument, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := wanted("orgs")
			tc.change(w, s)
			_, err := w.update(s, tc.org)
			require.Error(t, err)
			assert.Equal(t, tc.want, svcerr.Code(err), "%v", err)
			if tc.reason != "" {
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, string(tc.reason), reason)
			}
			assert.Nil(t, w.stored(), "nothing is stored")
		})
	}
}

func TestUpdate_TurningOffAlwaysWorks(t *testing.T) {
	w := newWorld(t)
	w.on("orgs", "org-1")
	w.left = "org-1"
	w.conns.ListFunc = func(context.Context, string, string) ([]*core.Connection, error) { return nil, errors.New("down") }
	w.slack.AddressFunc = func(context.Context, string, string, *core.Connection) (string, error) {
		return "", errors.New("down")
	}
	s := wanted("orgs")
	s.Enabled = false
	got, err := w.update(s, "")
	require.NoError(t, err)
	assert.False(t, got.GetSettings().GetEnabled())
	assert.False(t, w.stored().Enabled)
	assert.Equal(t, "U0ADA", w.stored().Address, "kept for when she turns it on again")
}

func TestUpdate_OffStoresNoConnectionThatWasNotChecked(t *testing.T) {
	w := newWorld(t)
	s := wanted("bobs")
	s.Enabled = false
	_, err := w.update(s, "")
	require.NoError(t, err)
	assert.Empty(t, w.stored().ConnectionID)
	assert.Empty(t, w.stored().Address)
}

func TestGet_SaysAtOnceThatTheSavedConnectionIsGone(t *testing.T) {
	w := newWorld(t)
	w.on("orgs", "org-1")
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_UNSPECIFIED, w.state("").GetProblem())
	w.orgs.Status = core.ConnectionStatusNeedsReauth
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_NEEDS_RECONNECT, w.state("").GetProblem())
	w.left = "org-1"
	got := w.state("")
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_NOT_CONNECTED, got.GetProblem())
	assert.Len(t, got.GetConnections(), 1, "an org she left shows none of its connections")
}

func TestSendTest_OnlyToTheCaller(t *testing.T) {
	w := newWorld(t)
	w.on("orgs", "org-1")
	res, err := w.test()
	require.NoError(t, err)
	assert.Equal(t, pb.NotificationOutcome_NOTIFICATION_OUTCOME_SENT, res.GetOutcome())
	assert.Equal(t, []notify.Recipient{{UserID: "ada", ConnectionID: "orgs", Address: "U0ADA"}}, w.sent)
	assert.Equal(t, notify.ReasonTest, w.texts[0].Reason)
	assert.Equal(t, "org-1", w.texts[0].OrgID)
	assert.Empty(t, w.texts[0].Lines)

	_, err = w.test()
	assert.Equal(t, connect.CodeResourceExhausted, svcerr.Code(err), "%v", err)
	assert.Len(t, w.sent, 1)
	w.now = w.now.Add(10 * time.Second)
	_, err = w.test()
	require.NoError(t, err)
	assert.Len(t, w.sent, 2)
}

func TestSendTest_NotWhileOff(t *testing.T) {
	w := newWorld(t)
	_, err := w.test()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "never set up: %v", err)

	w.on("mine", "")
	w.cfg.Enabled = false
	_, err = w.test()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "the server's switch: %v", err)
	w.cfg.Enabled = true

	s := wanted("mine")
	s.Enabled = false
	_, err = w.update(s, "")
	require.NoError(t, err)
	_, err = w.test()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "her own switch: %v", err)
	assert.Empty(t, w.sent)
}

func TestSendTest_SaysWhatBecameOfIt(t *testing.T) {
	w := newWorld(t)
	w.on("mine", "")
	w.sendErr = &notify.NotSent{Problem: notify.ProblemNeedsReconnect}
	res, err := w.test()
	require.NoError(t, err)
	assert.Equal(t, pb.NotificationOutcome_NOTIFICATION_OUTCOME_NOT_SENT, res.GetOutcome())
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_NEEDS_RECONNECT, res.GetProblem())

	w.now, w.sendErr = w.now.Add(time.Minute), errors.New("timeout")
	res, err = w.test()
	require.NoError(t, err)
	assert.Equal(t, pb.NotificationOutcome_NOTIFICATION_OUTCOME_UNCERTAIN, res.GetOutcome())
}

func TestSendTest_ThatWorksClearsTheProblem(t *testing.T) {
	for problem, cleared := range map[notify.Problem]bool{notify.ProblemUnavailable: true, notify.ProblemNotAllowed: false} {
		t.Run(string(problem), func(t *testing.T) {
			w := newWorld(t)
			w.on("mine", "")
			require.NoError(t, store.RecordNotificationProblem(t.Context(), w.env.ORM, w.stored(), string(problem), w.now, w.now.Add(time.Hour)))
			w.now = w.now.Add(time.Minute)
			_, err := w.test()
			require.NoError(t, err)
			assert.Equal(t, cleared, w.stored().Problem == "")
		})
	}
}

const push = pb.NotificationChannel_NOTIFICATION_CHANNEL_PUSH

func wantedPush() *pb.NotificationSettings {
	s := wanted("")
	s.Channel = push
	return s
}

func (w *world) storedPush() *core.NotificationChannel {
	w.t.Helper()
	s, err := store.GetNotificationChannelSettings(w.t.Context(), w.env.ORM, "ada", "push")
	require.NoError(w.t, err)
	return s
}

func (w *world) all() []*pb.NotificationChannelState {
	w.t.Helper()
	res, err := w.svc.GetNotificationSettings(ada(), connect.NewRequest(&pb.GetNotificationSettingsRequest{}))
	require.NoError(w.t, err)
	return res.Msg.GetChannels()
}

func (w *world) testPush() (*pb.SendTestNotificationResponse, error) {
	res, err := w.svc.SendTestNotification(ada(), connect.NewRequest(&pb.SendTestNotificationRequest{Channel: push}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func TestPush_WithoutAKeyThereIsNone(t *testing.T) {
	w := newWorld(t)
	w.devices = 1
	assert.Len(t, w.all(), 1, "Slack alone")
	_, err := w.update(wantedPush(), "")
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	_, err = w.testPush()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Nil(t, w.storedPush())
	assert.Empty(t, w.pushed)

	// The key went away while she had it on: she can still turn it off.
	w.hasKey = true
	_, err = w.update(wantedPush(), "")
	require.NoError(t, err)
	w.hasKey = false
	off := wantedPush()
	off.Enabled = false
	_, err = w.update(off, "")
	require.NoError(t, err)
	assert.False(t, w.storedPush().Enabled)
}

func TestPush_IsOffUntilTurnedOn(t *testing.T) {
	w := newWorld(t)
	w.hasKey, w.devices = true, 1
	channels := w.all()
	require.Len(t, channels, 2)
	got := channels[1].GetSettings()
	assert.Equal(t, push, got.GetChannel())
	assert.False(t, got.GetEnabled(), "a device alone does not turn it on")
	assert.False(t, got.GetIncludeChatTitles())
	assert.Empty(t, channels[1].GetConnections())

	want := wantedPush()
	state, err := w.update(want, "")
	require.NoError(t, err)
	assert.True(t, proto.Equal(want, state.GetSettings()), "want %v", want)
	assert.True(t, proto.Equal(want, w.all()[1].GetSettings()), "want %v", want)
	assert.Nil(t, w.stored(), "Slack's settings are apart")
	assert.Empty(t, w.addresses, "Slack is not asked")
}

func TestPush_NeedsADevice(t *testing.T) {
	w := newWorld(t)
	w.hasKey = true
	_, err := w.update(wantedPush(), "")
	reason, _ := svcerr.ReasonOf(err)
	assert.Equal(t, string(notify.ProblemNotConnected), reason, "%v", err)
	assert.Nil(t, w.storedPush())

	w.devices = 1
	_, err = w.update(wantedPush(), "")
	require.NoError(t, err)
	w.devices = 0
	assert.Equal(t, pb.NotificationProblem_NOTIFICATION_PROBLEM_NOT_CONNECTED, w.all()[1].GetProblem(), "her last device went")
	change := wantedPush()
	change.DigestMinute = 600
	_, err = w.update(change, "")
	require.NoError(t, err, "what is on can still be changed")
}

func TestPush_ATestIsHerOwnAndObeysTheSwitch(t *testing.T) {
	w := newWorld(t)
	w.hasKey, w.devices = true, 1
	_, err := w.testPush()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "it is off: %v", err)
	_, err = w.update(wantedPush(), "")
	require.NoError(t, err)

	w.cfg.Enabled = false
	_, err = w.testPush()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "the server's switch: %v", err)
	assert.Empty(t, w.pushed)

	w.cfg.Enabled = true
	res, err := w.testPush()
	require.NoError(t, err)
	assert.Equal(t, pb.NotificationOutcome_NOTIFICATION_OUTCOME_SENT, res.GetOutcome())
	require.Len(t, w.pushed, 1)
	assert.Equal(t, notify.ReasonTest, w.pushed[0].Reason)
	assert.Empty(t, w.sent, "not to Slack")
}
