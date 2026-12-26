// forge:deps — consumer-declared interfaces for this package's Deps.
package notification

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
)

// Settings stores people's channel settings. store.NotificationChannelExtStore
// satisfies it.
type Settings interface {
	GetNotificationChannelSettings(ctx context.Context, userID, channel string) (*core.NotificationChannel, error)
	SaveNotificationChannelSettings(ctx context.Context, s *core.NotificationChannel, now time.Time) error
	ClaimNotificationTest(ctx context.Context, s *core.NotificationChannel, since, now time.Time) (bool, error)
	RecordNotificationProblem(ctx context.Context, s *core.NotificationChannel, problem string, now, checkAt time.Time) error
}

// Connections lists a person's own connections, and those of an org they are a
// live member of. *connections.Service is one.
type Connections interface {
	List(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
	ListOrg(ctx context.Context, userID, orgID, integrationID string) ([]*core.Connection, error)
}

// Push sends to a person's devices. pushchannel.Service is one.
type Push interface {
	Available() bool
	HasDevice(ctx context.Context, userID string) (bool, error)
	Send(ctx context.Context, to notify.Recipient, m notify.Message) error
}

// Slack finds a person in a workspace and sends to them. slackchannel.Service is
// one.
type Slack interface {
	Address(ctx context.Context, userID, email string, c *core.Connection) (string, error)
	Send(ctx context.Context, to notify.Recipient, m notify.Message) error
}
