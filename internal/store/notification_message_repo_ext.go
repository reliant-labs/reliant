// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for NotificationMessage (notification_messages): the
// messages handed to a channel outside the app (internal/notify). A message is
// written, and its items claimed, before it is sent, so no other server sends
// them too, and what a crash left unfinished is found again.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// NotificationMessageExtra carries fields on NotificationMessage that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type NotificationMessageExtra struct {
}

// errNothingClaimed rolls back a message none of whose items were free.
var errNothingClaimed = errors.New("notification message: nothing to claim")

// ClaimNotificationMessage writes m, about to be sent with the settings s, and
// claims its items, counting this mention of each. It returns the ids it
// claimed: those that changed since items was read are left out, as another
// pass held or told of them meanwhile, and whether and when to mention them
// again is for the next pass to decide. None means the message must not be
// sent: nothing was free, the person changed the settings since s was read, or
// today's summary exists.
func ClaimNotificationMessage(ctx context.Context, db orm.Context, s *core.NotificationChannel, m *core.NotificationMessage, items []core.NotificationItem) ([]string, error) {
	ids, mentions, stateAt := make([]string, len(items)), make([]int, len(items)), make([]time.Time, len(items))
	for i, it := range items {
		ids[i], mentions[i], stateAt[i] = it.ItemID, it.Mentions, it.StateAt
	}
	var claimed []string
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		claimed = nil
		var current []string
		if err := db.Bun().NewRaw(`SELECT channel FROM notification_channels
WHERE user_id = ?0 AND channel = ?1 AND enabled AND updated_at = ?2 FOR UPDATE`, m.UserID, m.Channel, s.UpdatedAt).Scan(ctx, &current); err != nil {
			return err
		}
		if len(current) == 0 {
			return errNothingClaimed
		}
		if err := db.Bun().NewRaw(`
UPDATE notification_items n SET state = 'sending', mentions = n.mentions + 1, message_id = ?5, state_at = ?6
FROM unnest(?2::text[], ?3::integer[], ?4::timestamptz[]) AS planned(item_id, mentions, state_at)
WHERE n.user_id = ?0 AND n.channel = ?1 AND n.item_id = planned.item_id AND n.state IN ('waiting', 'uncertain')
    AND n.mentions = planned.mentions AND n.state_at = planned.state_at
RETURNING n.item_id`, m.UserID, m.Channel, orm.Arg(ids), orm.Arg(mentions), orm.Arg(stateAt), m.ID, m.CreatedAt).Scan(ctx, &claimed); err != nil {
			return err
		}
		if len(claimed) == 0 {
			return errNothingClaimed
		}
		_, err := db.Bun().NewRaw(`
INSERT INTO notification_messages (id, user_id, channel, org_id, reason, state, item_count, digest_day, created_at)
VALUES (?0, ?1, ?2, ?3, ?4, 'sending', ?5, NULLIF(?6, '')::date, ?7)`,
			m.ID, m.UserID, m.Channel, m.OrgID, m.Reason, len(claimed), m.DigestDay, m.CreatedAt).Exec(ctx)
		return err
	})
	if errors.Is(err, errNothingClaimed) || orm.IsUniqueViolation(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to claim a notification message: %w", err)
	}
	return claimed, nil
}

// SettleNotificationMessage records how message id ended. The items of one that
// was certainly not sent are free again, this mention not counted. It does
// nothing for a message already settled.
func SettleNotificationMessage(ctx context.Context, db orm.Context, id string, outcome core.NotificationOutcome, problem string, now time.Time) error {
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := db.Bun().NewRaw(`UPDATE notification_messages SET state = ?1, problem = ?2, finished_at = ?3
WHERE id = ?0 AND state = 'sending'`, id, string(outcome), problem, now).Exec(ctx); err != nil {
			return err
		}
		return settleNotificationItems(ctx, db, []string{id}, outcome, now)
	})
	if err != nil {
		return fmt.Errorf("failed to settle a notification message: %w", err)
	}
	return nil
}

func settleNotificationItems(ctx context.Context, db orm.Context, messageIDs []string, outcome core.NotificationOutcome, now time.Time) error {
	state, uncounted := core.NotificationItemSent, 0
	switch outcome {
	case core.NotificationUncertain:
		state = core.NotificationItemUncertain
	case core.NotificationNotSent:
		state, uncounted = core.NotificationItemWaiting, 1
	}
	_, err := db.Bun().NewRaw(`UPDATE notification_items SET state = ?1, mentions = mentions - ?2, state_at = ?3
WHERE message_id = ANY(?0) AND state = 'sending'`, orm.Arg(messageIDs), string(state), uncounted, now).Exec(ctx)
	return err
}

// SettleAbandonedNotificationMessages settles as uncertain the messages still
// being sent that were written before before: their server stopped, and whether
// they arrived is unknown. It returns how many.
func SettleAbandonedNotificationMessages(ctx context.Context, db orm.Context, before, now time.Time) (int, error) {
	var ids []string
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		ids = nil
		if err := db.Bun().NewRaw(`UPDATE notification_messages SET state = 'uncertain', finished_at = ?1
WHERE state = 'sending' AND created_at < ?0 RETURNING id`, before, now).Scan(ctx, &ids); err != nil || len(ids) == 0 {
			return err
		}
		return settleNotificationItems(ctx, db, ids, core.NotificationUncertain, now)
	})
	if err != nil {
		return 0, fmt.Errorf("failed to settle the abandoned notification messages: %w", err)
	}
	return len(ids), nil
}

// NotificationHistories is, by org, what the channel last sent userID, or may
// have sent, and when the org's policy last refused it.
func NotificationHistories(ctx context.Context, db orm.Context, userID, channel string) (map[string]core.NotificationHistory, error) {
	var rows []struct {
		OrgID   string     `bun:"org_id"`
		At      *time.Time `bun:"at"`
		Day     string     `bun:"day"`
		Refused *time.Time `bun:"refused"`
	}
	err := db.Bun().NewRaw(`
SELECT org_id,
    max(created_at) FILTER (WHERE state <> 'not_sent') AS at,
    COALESCE(to_char(max(digest_day) FILTER (WHERE state <> 'not_sent'), 'YYYY-MM-DD'), '') AS day,
    max(created_at) FILTER (WHERE state = 'not_sent' AND problem = 'not_allowed') AS refused
FROM notification_messages
WHERE user_id = ?0 AND channel = ?1
GROUP BY org_id`, userID, channel).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to read a notification channel's history: %w", err)
	}
	out := make(map[string]core.NotificationHistory, len(rows))
	for _, r := range rows {
		h := core.NotificationHistory{LastDigestDay: r.Day}
		if r.At != nil {
			h.LastMessageAt = *r.At
		}
		if r.Refused != nil {
			h.RefusedAt = *r.Refused
		}
		out[r.OrgID] = h
	}
	return out, nil
}

// PruneNotifications deletes the messages written before before and the items
// last found open before it.
func PruneNotifications(ctx context.Context, db orm.Context, before time.Time) (int64, error) {
	var deleted int64
	for _, statement := range []string{
		`DELETE FROM notification_messages WHERE created_at < ?0 AND state <> 'sending'`,
		`DELETE FROM notification_items WHERE last_seen_at < ?0 AND state <> 'sending'`,
	} {
		res, err := db.Bun().NewRaw(statement, before).Exec(ctx)
		if err != nil {
			return deleted, fmt.Errorf("failed to delete old notification records: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil {
			deleted += n
		}
	}
	return deleted, nil
}
