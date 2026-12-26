// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for NotificationChannel (notification_channels): a
// person's settings for each channel outside the app, and the sender's lease on
// them (internal/notify). Every read of one person's rows takes their user id.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// NotificationChannelExtra carries fields on NotificationChannel that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type NotificationChannelExtra struct {
}

// ClaimDueNotificationChannels takes up to limit channels that are on and due
// at now, the longest due first, and makes each due again at next. Rows another
// server is taking are skipped.
func ClaimDueNotificationChannels(ctx context.Context, db orm.Context, now, next time.Time, limit int) ([]*core.NotificationChannel, error) {
	var rows []*NotificationChannel
	err := db.Bun().NewRaw(`
UPDATE notification_channels c SET check_at = ?1
WHERE (c.user_id, c.channel) IN (
    SELECT user_id, channel FROM notification_channels
    WHERE enabled AND check_at <= ?0
    ORDER BY check_at, user_id, channel
    LIMIT ?2
    FOR UPDATE SKIP LOCKED)
RETURNING `+columnsOf[NotificationChannel]("c"), now, next, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to claim the notification channels that are due: %w", err)
	}
	out := make([]*core.NotificationChannel, len(rows))
	for i, row := range rows {
		out[i] = notificationChannelToCore(row)
	}
	return out, nil
}

// GetNotificationChannelSettings is userID's settings for channel, nil when
// they never saved any.
func GetNotificationChannelSettings(ctx context.Context, db orm.Context, userID, channel string) (*core.NotificationChannel, error) {
	var row NotificationChannel
	err := db.Bun().NewSelect().Model(&row).ColumnExpr("?TableColumns").
		Where("user_id = ? AND channel = ?", userID, channel).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the notification settings: %w", err)
	}
	return notificationChannelToCore(&row), nil
}

// SaveNotificationChannelSettings stores s as the person's settings at now and
// makes the channel due at once, its last problem forgotten. Turning it on
// starts it afresh: what is open then is not news. The sender's own columns are
// not taken from s.
func SaveNotificationChannelSettings(ctx context.Context, db orm.Context, s *core.NotificationChannel, now time.Time) error {
	if s == nil || s.UserID == "" || s.Channel == "" {
		return errors.New("notification settings: no person or channel")
	}
	var enabledAt *time.Time
	if s.Enabled {
		enabledAt = &now
	}
	row := &NotificationChannel{
		UserID: s.UserID, Channel: s.Channel, Enabled: s.Enabled,
		ConnectionID: s.ConnectionID, ConnectionOrgID: s.ConnectionOrgID, Address: s.Address,
		Blocked: string(s.Blocked), NeedsYou: string(s.NeedsYou), Automations: string(s.Automations), Notices: string(s.Notices),
		TimeZone: s.TimeZone, QuietEnabled: s.QuietEnabled, QuietStart: int32(s.QuietStart), QuietEnd: int32(s.QuietEnd),
		QuietAllowBlocked: s.QuietAllowBlocked, DigestMinute: int32(s.DigestMinute), IncludeTitles: s.IncludeTitles,
		EnabledAt: enabledAt, CheckAt: now, CreatedAt: now, UpdatedAt: now,
	}
	q := db.Bun().NewInsert().Model(row).On("CONFLICT (user_id, channel) DO UPDATE")
	for _, column := range []string{
		"enabled", "connection_id", "connection_org_id", "address", "blocked", "needs_you", "automations", "notices",
		"time_zone", "quiet_enabled", "quiet_start", "quiet_end", "quiet_allow_blocked", "digest_minute", "include_titles",
		"problem", "problem_at", "check_at", "updated_at",
	} {
		q = q.Set(column + " = EXCLUDED." + column)
	}
	_, err := q.
		Set("enabled_at = CASE WHEN notification_channels.enabled AND EXCLUDED.enabled THEN notification_channels.enabled_at ELSE EXCLUDED.enabled_at END").
		Set("baseline_at = CASE WHEN notification_channels.enabled AND EXCLUDED.enabled THEN notification_channels.baseline_at END").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to save the notification settings: %w", err)
	}
	return nil
}

// ClaimNotificationTest takes the right to send the person of s one test through
// its channel: false when one was sent after since, or when they turned the
// channel off or changed its settings since s was read.
func ClaimNotificationTest(ctx context.Context, db orm.Context, s *core.NotificationChannel, since, now time.Time) (bool, error) {
	var claimed []string
	if err := db.Bun().NewRaw(`
UPDATE notification_channels SET test_sent_at = ?4
WHERE user_id = ?0 AND channel = ?1 AND enabled AND updated_at = ?2 AND (test_sent_at IS NULL OR test_sent_at <= ?3)
RETURNING channel`, s.UserID, s.Channel, s.UpdatedAt, since, now).Scan(ctx, &claimed); err != nil {
		return false, fmt.Errorf("failed to claim a notification test: %w", err)
	}
	return len(claimed) == 1, nil
}

// RecordNotificationProblem records why the channel could not send, and when to
// try again; an empty problem says it works. It does nothing when the person
// changed the settings since s was read.
func RecordNotificationProblem(ctx context.Context, db orm.Context, s *core.NotificationChannel, problem string, now, checkAt time.Time) error {
	_, err := db.Bun().NewRaw(`
UPDATE notification_channels
SET problem = ?3, problem_at = CASE WHEN ?3 = '' THEN NULL ELSE ?4::timestamptz END, check_at = ?5
WHERE user_id = ?0 AND channel = ?1 AND updated_at = ?2`, s.UserID, s.Channel, s.UpdatedAt, problem, now, checkAt).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to record a notification channel's problem: %w", err)
	}
	return nil
}

// WakeNotificationChannel makes the person's channel due at once if it is on and
// waits because it had nothing to send with. It turns nothing on.
func WakeNotificationChannel(ctx context.Context, db orm.Context, userID, channel string, now time.Time) error {
	_, err := db.Bun().NewRaw(`
UPDATE notification_channels SET check_at = ?2, problem = '', problem_at = NULL
WHERE user_id = ?0 AND channel = ?1 AND enabled AND problem = 'not_connected'`, userID, channel, now).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to wake a notification channel: %w", err)
	}
	return nil
}

func notificationChannelToCore(r *NotificationChannel) *core.NotificationChannel {
	return &core.NotificationChannel{
		UserID: r.UserID, Channel: r.Channel, Enabled: r.Enabled,
		ConnectionID: r.ConnectionID, ConnectionOrgID: r.ConnectionOrgID, Address: r.Address,
		Blocked: core.NotificationDelivery(r.Blocked), NeedsYou: core.NotificationDelivery(r.NeedsYou),
		Automations: core.NotificationDelivery(r.Automations), Notices: core.NotificationDelivery(r.Notices),
		TimeZone: r.TimeZone, QuietEnabled: r.QuietEnabled, QuietStart: int(r.QuietStart), QuietEnd: int(r.QuietEnd),
		QuietAllowBlocked: r.QuietAllowBlocked, DigestMinute: int(r.DigestMinute), IncludeTitles: r.IncludeTitles,
		EnabledAt: r.EnabledAt, BaselineAt: r.BaselineAt, Problem: r.Problem, ProblemAt: r.ProblemAt, UpdatedAt: r.UpdatedAt,
	}
}
