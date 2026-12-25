// forge:deps — consumer-declared interfaces for this package's Deps.
package pushchannel

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/webpush"
)

// Devices stores people's devices. store.PushSubscriptionExtStore satisfies it.
type Devices interface {
	ListPushDevices(ctx context.Context, userID, vapidPublicKey string) ([]*core.PushDevice, error)
	MarkPushDeviceSent(ctx context.Context, id, endpoint string, now time.Time) error
	DropGonePushDevice(ctx context.Context, d *core.PushDevice) error
}

// Sender posts one message to one browser. webpush.Service is one.
type Sender interface {
	PublicKey() string
	Send(ctx context.Context, sub webpush.Subscription, m webpush.Message) webpush.Result
}
