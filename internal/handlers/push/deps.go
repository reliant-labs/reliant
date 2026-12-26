// forge:deps — consumer-declared interfaces for this package's Deps.
package push

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/session"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

// Devices stores people's devices. store.PushSubscriptionExtStore satisfies it.
type Devices interface {
	SavePushDevice(ctx context.Context, d *core.PushDevice, limit int) (*core.PushDevice, error)
	ListPushDevices(ctx context.Context, userID, vapidPublicKey string) ([]*core.PushDevice, error)
	RemovePushDevice(ctx context.Context, userID, id string) error
	ClaimPushTest(ctx context.Context, userID, id string, since, now time.Time) (*core.PushDevice, bool, error)
}

// Sender says whether this server can send, and what a browser must look like
// to be sent to. webpush.Service is one.
type Sender interface {
	PublicKey() string
	Check(sub webpush.Subscription) error
}

// Channel sends to one device. pushchannel.Service is one.
type Channel interface {
	SendToDevice(ctx context.Context, d *core.PushDevice, m notify.Message) webpush.Result
}

// Settings are people's notification settings. store.NotificationChannelExtStore
// satisfies it.
type Settings interface {
	WakeNotificationChannel(ctx context.Context, userID, channel string, now time.Time) error
}

// Sessions describes a server-side sign-in session. *session.Manager is one.
type Sessions interface {
	Info(ctx context.Context, id string) (session.Info, error)
}
