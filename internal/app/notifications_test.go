package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/notify/pushchannel"
	"github.com/reliant-labs/reliant/internal/notify/slackchannel"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Without a key the loop has no push channel at all: a person who has push on is
// never looked at for it, so nothing fails and nothing is tried again.
func TestNotifications_PushNeedsAKey(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	at := time.Now().UTC().Add(-time.Hour)
	s := notify.DefaultSettings("ada", notify.ChannelPush)
	s.Enabled, s.TimeZone = true, "UTC"
	require.NoError(t, store.SaveNotificationChannelSettings(t.Context(), env.ORM, s, at))

	push := &pushchannel.MockService{
		NameFunc:      func() notify.ChannelName { return notify.ChannelPush },
		AvailableFunc: func() bool { return false },
	}
	n, err := NewNotifications(NotificationsDeps{
		DB: env.ORM, Inbox: &inbox.Service{}, Orgs: &orgs.Resolver{}, Push: push,
		Slack:  &slackchannel.MockService{NameFunc: func() notify.ChannelName { return notify.ChannelSlack }},
		Config: &configv1.NotificationsConfig{Enabled: true, AppUrl: "https://app.example.test"},
	})
	require.NoError(t, err)
	sent, err := n.dispatcher.Pass(context.Background())
	require.NoError(t, err)
	assert.Zero(t, sent)
	assert.Zero(t, push.CallCount("Send"))
	got, err := store.GetNotificationChannelSettings(t.Context(), env.ORM, "ada", string(notify.ChannelPush))
	require.NoError(t, err)
	assert.Equal(t, core.NotificationNow, got.Blocked)
	assert.Empty(t, got.Problem)
}
