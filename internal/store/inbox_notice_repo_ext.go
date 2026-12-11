// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for InboxNotice (inbox_notices): the notices a
// workflow puts in a person's Inbox with the notify tool. The Inbox handler
// lists them (ListInboxNotices); the notify tool writes them
// (InsertInboxNotice) under an atomic per-run cap. Every read
// takes the recipient and fails closed on an empty one.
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

// InboxNoticeExtra carries fields on InboxNotice that are NOT columns — computed
// values, transient state, anything derived rather than stored. InboxNotice is
// embedded on InboxNoticeExtra (see inbox_notice_orm.go), so a field added here is a field on
// every InboxNotice value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type InboxNoticeExtra struct {
}

// errEmptyNoticeRecipient refuses a notice read or write with no recipient.
var errEmptyNoticeRecipient = errors.New("inbox notice: empty recipient")

// InsertInboxNotice stores n and returns its id. A notice whose DedupeKey the
// recipient already has is not stored again: the existing notice's id is
// returned with created false. n.ID and the timestamps are the caller's.
func InsertInboxNotice(ctx context.Context, db orm.Context, n *core.InboxNotice) (id string, created bool, err error) {
	if n == nil || n.UserID == "" {
		return "", false, errEmptyNoticeRecipient
	}
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// Serialize all writers for this run across server processes. Read
		// committed gives each query a fresh snapshot after acquiring the lock.
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "inbox-notices:"+n.RunID); err != nil {
			return fmt.Errorf("failed to lock the run's inbox notices: %w", err)
		}
		if n.DedupeKey != "" {
			err := db.Bun().NewRaw(`SELECT id FROM inbox_notices WHERE user_id = ?0 AND dedupe_key = ?1`, n.UserID, n.DedupeKey).Scan(ctx, &id)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("failed to read the existing inbox notice: %w", err)
			}
		}
		sent, err := CountRunInboxNotices(ctx, db, n.RunID)
		if err != nil {
			return err
		}
		if sent >= core.InboxNoticesPerRun {
			return fmt.Errorf("this run already sent %d notices, the most one run may send", core.InboxNoticesPerRun)
		}
		id, created, err = insertInboxNotice(ctx, db, n)
		return err
	})
	if err != nil {
		return "", false, err
	}
	return id, created, nil
}

func insertInboxNotice(ctx context.Context, db orm.Context, n *core.InboxNotice) (string, bool, error) {
	row := &InboxNotice{
		ID: n.ID, UserID: n.UserID, SenderUserID: n.SenderUserID, OrgID: n.OrgID,
		ChatID: n.ChatID, RunID: n.RunID, ProjectID: n.ProjectID, WorkflowName: n.WorkflowName,
		Title: n.Title, BodyMd: n.BodyMD, Link: n.Link, DedupeKey: n.DedupeKey,
		CreatedAt: n.CreatedAt, ExpiresAt: n.ExpiresAt,
	}
	res, err := db.Bun().NewInsert().Model(row).
		On("CONFLICT (user_id, dedupe_key) WHERE dedupe_key <> '' DO NOTHING").
		Exec(ctx)
	if err != nil {
		return "", false, fmt.Errorf("failed to insert inbox notice: %w", err)
	}
	if affected, err := res.RowsAffected(); err == nil && affected == 1 {
		return n.ID, true, nil
	}
	// The recipient already has a notice with this key.
	var existing string
	err = db.Bun().NewRaw(`SELECT id FROM inbox_notices WHERE user_id = ?0 AND dedupe_key = ?1 AND dedupe_key <> ''`,
		n.UserID, n.DedupeKey).Scan(ctx, &existing)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("inbox notice %q was neither inserted nor found", n.DedupeKey)
	}
	if err != nil {
		return "", false, fmt.Errorf("failed to read the existing inbox notice: %w", err)
	}
	return existing, false, nil
}

// inboxNoticeRow is a listed notice with what it is about, read beside it.
type inboxNoticeRow struct {
	InboxNotice
	ProjectName string `bun:"project_name,scanonly"`
	ChatTitle   string `bun:"chat_title,scanonly"`
	ChatLive    bool   `bun:"chat_live,scanonly"`
}

// ListInboxNotices is userID's notices that have not expired at now, newest
// first, at most limit, with the name of their project and the title of their
// chat while those exist. The recipient's dismissals are excluded before the
// limit so dismissing newer notices reveals older ones.
func ListInboxNotices(ctx context.Context, db orm.Context, userID string, now time.Time, limit int) ([]*core.InboxNotice, error) {
	if userID == "" {
		return nil, errEmptyNoticeRecipient
	}
	var rows []inboxNoticeRow
	err := db.Bun().NewRaw(`
SELECT `+columnsOf[InboxNotice]("n")+`,
    COALESCE(p.name, '') AS project_name,
    COALESCE(c.title, '') AS chat_title,
    (c.id IS NOT NULL) AS chat_live
FROM inbox_notices n
LEFT JOIN projects p ON p.id = n.project_id AND n.project_id <> ''
LEFT JOIN chats c ON c.id = n.chat_id AND n.chat_id <> ''
WHERE n.user_id = ?0 AND n.expires_at > ?1
  AND NOT EXISTS (
    SELECT 1 FROM inbox_dismissals d
    WHERE d.user_id = n.user_id AND d.item_id = 'notice:' || n.id
  )
ORDER BY n.created_at DESC, n.id
LIMIT ?2`, userID, now, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list inbox notices: %w", err)
	}
	out := make([]*core.InboxNotice, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = &core.InboxNotice{
			ID: r.ID, UserID: r.UserID, SenderUserID: r.SenderUserID, OrgID: r.OrgID,
			ChatID: r.ChatID, RunID: r.RunID, ProjectID: r.ProjectID, WorkflowName: r.WorkflowName,
			Title: r.Title, BodyMD: r.BodyMd, Link: r.Link, DedupeKey: r.DedupeKey,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
			ProjectName: r.ProjectName, ChatTitle: r.ChatTitle, ChatLive: r.ChatLive,
		}
	}
	return out, nil
}

// CountRunInboxNotices is how many notices run runID has sent, to anyone: what
// the notify tool's per-run cap counts.
func CountRunInboxNotices(ctx context.Context, db orm.Context, runID string) (int, error) {
	if runID == "" {
		return 0, nil
	}
	var n int
	if err := db.Bun().NewRaw(`SELECT count(*) FROM inbox_notices WHERE run_id = ?0`, runID).Scan(ctx, &n); err != nil {
		return 0, fmt.Errorf("failed to count the run's inbox notices: %w", err)
	}
	return n, nil
}
