// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for NotificationItem (notification_items): which Inbox
// items a channel already told a person about (internal/notify). A message
// claims its items in notification_message_repo_ext.go.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// NotificationItemExtra carries fields on NotificationItem that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type NotificationItemExtra struct {
}

// RecordNotificationSightings records the items a pass found open in the
// person's Inbox and returns what s's channel did about each so far, by item id.
// A skipped one is never sent, unless a message about it is on its way. With
// baseline, the pass is the channel's first since it was turned on. It records
// nothing for a channel that was deleted, or whose settings the person changed,
// since s was read: a group that was off may be on now, and skipping is final.
func RecordNotificationSightings(ctx context.Context, db orm.Context, s *core.NotificationChannel, items []core.NotificationSighting, baseline bool, now time.Time) (map[string]core.NotificationItem, error) {
	if s == nil || s.UserID == "" || s.Channel == "" {
		return nil, errors.New("notification items: no person or channel")
	}
	ids, skip := make([]string, len(items)), make([]bool, len(items))
	for i, it := range items {
		ids[i], skip[i] = it.ItemID, it.Skip
	}
	out := make(map[string]core.NotificationItem, len(items))
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if baseline {
			if _, err := db.Bun().NewRaw(`UPDATE notification_channels SET baseline_at = ?2
WHERE user_id = ?0 AND channel = ?1 AND enabled AND updated_at = ?3 AND baseline_at IS NULL`, s.UserID, s.Channel, now, s.UpdatedAt).Exec(ctx); err != nil {
				return err
			}
		}
		if len(items) == 0 {
			return nil
		}
		// An open item's row is written again once a day at most, for
		// PruneNotifications.
		if _, err := db.Bun().NewRaw(`
INSERT INTO notification_items AS n (user_id, channel, item_id, state, first_seen_at, last_seen_at, state_at)
SELECT c.user_id, c.channel, seen.item_id, CASE WHEN seen.skip THEN 'skipped' ELSE 'waiting' END, ?4, ?4, ?4
FROM unnest(?2::text[], ?3::boolean[]) AS seen(item_id, skip)
JOIN notification_channels c ON c.user_id = ?0 AND c.channel = ?1 AND c.enabled AND c.updated_at = ?5
ORDER BY seen.item_id
ON CONFLICT (user_id, channel, item_id) DO UPDATE SET
    last_seen_at = EXCLUDED.last_seen_at,
    state = CASE WHEN EXCLUDED.state = 'skipped' AND n.state IN ('waiting', 'uncertain') THEN 'skipped' ELSE n.state END,
    state_at = CASE WHEN EXCLUDED.state = 'skipped' AND n.state IN ('waiting', 'uncertain') THEN EXCLUDED.state_at ELSE n.state_at END
WHERE n.last_seen_at < EXCLUDED.last_seen_at - interval '1 day'
   OR (EXCLUDED.state = 'skipped' AND n.state IN ('waiting', 'uncertain'))`,
			s.UserID, s.Channel, orm.Arg(ids), orm.Arg(skip), now, s.UpdatedAt).Exec(ctx); err != nil {
			return err
		}
		var rows []NotificationItem
		if err := db.Bun().NewSelect().Model(&rows).ColumnExpr("?TableColumns").
			Where("user_id = ? AND channel = ? AND item_id = ANY(?)", s.UserID, s.Channel, orm.Arg(ids)).Scan(ctx); err != nil {
			return err
		}
		for _, r := range rows {
			out[r.ItemID] = core.NotificationItem{
				ItemID: r.ItemID, State: core.NotificationItemState(r.State), Mentions: int(r.Mentions),
				FirstSeenAt: r.FirstSeenAt, StateAt: r.StateAt,
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to record the inbox items a notification channel saw: %w", err)
	}
	return out, nil
}

// ListReadNotificationChats is which of chatIDs are userID's and read.
func ListReadNotificationChats(ctx context.Context, db orm.Context, userID string, chatIDs []string) (map[string]bool, error) {
	if userID == "" || len(chatIDs) == 0 {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewRaw(`SELECT id FROM chats WHERE user_id = ?0 AND id = ANY(?1) AND unread = 0`,
		userID, orm.Arg(chatIDs)).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("failed to list the read chats of a notification: %w", err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}
