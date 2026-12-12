// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for InboxNoticeNudge (inbox_notice_nudges): the
// worker's record of each daily email nudge it asked control-plane to send
// about a member's unread Inbox notices (workersetup/member_nudge.go).
// DueInboxNudges finds who is due one; RecordInboxNudge records the ask.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// InboxNoticeNudgeExtra carries fields on InboxNoticeNudge that are NOT columns — computed
// values, transient state, anything derived rather than stored. InboxNoticeNudge is
// embedded on InboxNoticeNudgeExtra (see inbox_notice_nudge_orm.go), so a field added here is a field on
// every InboxNoticeNudge value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type InboxNoticeNudgeExtra struct {
}

// InboxNudgeDue is one member and org due a nudge: how many of their notices
// of that org are unread (not dismissed, not expired).
type InboxNudgeDue struct {
	UserID string `bun:"user_id"`
	OrgID  string `bun:"org_id"`
	Unread int    `bun:"unread"`
}

// DueInboxNudges is every member and org, at most limit, with unread notices
// at now (not dismissed in the Inbox, item "notice:<id>", and not expired)
// that are due a nudge: none asked for today (day, UTC), and a notice that
// arrived unread after the last supported ask and at least grace before now
// (time to see it in the app first). Unsupported asks throttle only their day.
// Notices of no org are never nudged about.
func DueInboxNudges(ctx context.Context, db orm.Context, now time.Time, day time.Time, grace time.Duration, limit int) ([]InboxNudgeDue, error) {
	var rows []InboxNudgeDue
	err := db.Bun().NewRaw(`
WITH unread AS (
    SELECT n.user_id, n.org_id, n.created_at
    FROM inbox_notices n
    LEFT JOIN inbox_dismissals d ON d.user_id = n.user_id AND d.item_id = 'notice:' || n.id
    WHERE n.org_id IS NOT NULL AND n.expires_at > ?0 AND d.user_id IS NULL
),
last AS (
    SELECT user_id, org_id, max(day) AS day,
           max(created_at) FILTER (WHERE outcome <> 'unsupported') AS at
    FROM inbox_notice_nudges
    GROUP BY user_id, org_id
)
SELECT u.user_id, u.org_id, count(*) AS unread
FROM unread u
LEFT JOIN last l ON l.user_id = u.user_id AND l.org_id = u.org_id
WHERE l.day IS DISTINCT FROM ?1::date
GROUP BY u.user_id, u.org_id, l.at
HAVING bool_or(u.created_at <= ?2 AND (l.at IS NULL OR u.created_at > l.at))
ORDER BY u.user_id, u.org_id
LIMIT ?3`, now, day.UTC().Format(time.DateOnly), now.Add(-grace), limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list the members due an inbox nudge: %w", err)
	}
	return rows, nil
}

// RecordInboxNudge records that userID was asked about for orgID on day, and
// what control-plane answered. A second record for the same day keeps the
// first.
func RecordInboxNudge(ctx context.Context, db orm.Context, userID, orgID string, day time.Time, unread int, outcome string, now time.Time) error {
	_, err := db.Bun().NewRaw(`
INSERT INTO inbox_notice_nudges (user_id, org_id, day, unread, outcome, created_at)
VALUES (?0, ?1, ?2::date, ?3, ?4, ?5)
ON CONFLICT (user_id, org_id, day) DO NOTHING`, userID, orgID, day.UTC().Format(time.DateOnly), unread, outcome, now).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to record an inbox nudge: %w", err)
	}
	return nil
}
