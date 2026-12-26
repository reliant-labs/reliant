// forge:deps — consumer-declared interfaces for this package's Deps.
package notify

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Inbox reads a person's Inbox without their session: everything open that they
// may read now, as their Inbox filters shape it. It leaves out the kinds only a
// signed-in person can be shown. inbox.Service is one.
type Inbox interface {
	OpenItems(ctx context.Context, userID string) ([]OpenItem, error)
}

// Orgs is the org a person acts in when nothing names one, "" for a deployment
// without orgs. *orgs.Resolver is one.
type Orgs interface {
	DefaultOrg(ctx context.Context, userID string) (string, error)
}

// Settings are the channels people turned on.
// store.NotificationChannelExtStore satisfies it.
type Settings interface {
	ClaimDueNotificationChannels(ctx context.Context, now, next time.Time, limit int) ([]*core.NotificationChannel, error)
	RecordNotificationProblem(ctx context.Context, s *core.NotificationChannel, problem string, now, checkAt time.Time) error
}

// Items is what each channel already told a person.
// store.NotificationItemExtStore satisfies it.
type Items interface {
	RecordNotificationSightings(ctx context.Context, s *core.NotificationChannel, items []core.NotificationSighting, baseline bool, now time.Time) (map[string]core.NotificationItem, error)
	ListReadNotificationChats(ctx context.Context, userID string, chatIDs []string) (map[string]bool, error)
}

// Messages are the messages handed to a channel.
// store.NotificationMessageExtStore satisfies it.
type Messages interface {
	ClaimNotificationMessage(ctx context.Context, s *core.NotificationChannel, m *core.NotificationMessage, items []core.NotificationItem) ([]string, error)
	SettleNotificationMessage(ctx context.Context, id string, outcome core.NotificationOutcome, problem string, now time.Time) error
	SettleAbandonedNotificationMessages(ctx context.Context, before, now time.Time) (int, error)
	NotificationHistories(ctx context.Context, userID, channel string) (map[string]core.NotificationHistory, error)
	PruneNotifications(ctx context.Context, before time.Time) (int64, error)
}
