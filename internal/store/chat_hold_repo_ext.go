// Copyright (c) 2027 Reliant Labs

// This is the custom-query seam for ChatHold (chat_holds): the reasons a chat
// is held for. The reads every start makes are beside LoadWorkflow
// (ListChatHolds, ListRunHolds), and ReleaseEndedChatHolds beside the other
// writes to a chat. Here is what sets and ends a hold.
//
// A hold is set under the chat's run-control lock (LockChatRunControl), which
// whoever saves a decision takes too. Ending one takes no lock of a chat.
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

// ChatHoldExtra carries fields on ChatHold that are not columns; each needs
// the `bun:"-"` tag.
type ChatHoldExtra struct {
}

// HoldChatOfDeletedProject holds chatID because its project is scheduled for
// deletion, and reports whether it is. The caller has the chat's run-control
// lock.
//
// The project row is locked FOR SHARE first, which conflicts with the lock a
// restore takes (a key share would not): of the two, the second waits and sees
// what the first did, so a restored project's chat is not held.
func HoldChatOfDeletedProject(ctx context.Context, db orm.Context, chatID string) (held bool, err error) {
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		held = false
		var projects []string
		if err := db.Bun().NewRaw(`
SELECT p.id FROM projects p
WHERE p.id = (SELECT project_id FROM chats WHERE id = ?0) AND p.delete_after IS NOT NULL AND p.purge_started_at IS NULL
FOR SHARE`, chatID).Scan(ctx, &projects); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("lock the chat's project: %w", err)
		}
		if len(projects) == 0 {
			return nil
		}
		// A reason that had ended applies again from now on.
		if _, err := db.Bun().NewRaw(`
INSERT INTO chat_holds (chat_id, reason) VALUES (?0, ?1)
ON CONFLICT (chat_id, reason) DO UPDATE SET ended_at = NULL, created_at = now() WHERE chat_holds.ended_at IS NOT NULL`,
			chatID, core.ChatHoldProjectDeleted).Exec(ctx); err != nil {
			return fmt.Errorf("hold the chat: %w", err)
		}
		held = true
		return nil
	})
	return held, err
}

// endProjectHoldsSQL ends the project_deleted holds that match a condition on
// h: first those whose run was never sent a pause, which go without a trace,
// then the others, which stay until the chat's owner continues it. In this
// order: a pause about to be sent (MarkHoldPauseSent) either finds its row gone
// or makes the first statement pass it over.
var endProjectHoldsSQL = [2]string{
	`DELETE FROM chat_holds h WHERE h.reason = ?0 AND h.pause_sent_at IS NULL AND `,
	`UPDATE chat_holds h SET ended_at = now() WHERE h.reason = ?0 AND h.ended_at IS NULL AND `,
}

func endProjectHolds(ctx context.Context, db orm.Context, where string, args ...any) error {
	for _, stmt := range endProjectHoldsSQL {
		if _, err := db.Bun().NewRaw(stmt+where, append([]any{core.ChatHoldProjectDeleted}, args...)...).Exec(ctx); err != nil {
			return fmt.Errorf("end the holds of a project's chats: %w", err)
		}
	}
	return nil
}

// endProjectChatHolds ends what projectID's chats are held for because of its
// deletion. Called in the transaction that restores it, after it has the
// project row.
func endProjectChatHolds(ctx context.Context, db orm.Context, projectID string) error {
	return endProjectHolds(ctx, db, `h.chat_id IN (SELECT id FROM chats WHERE project_id = ?1)`, projectID)
}

// EndHoldsOfLiveProjects ends the holds of chats whose project is not scheduled
// for deletion (any more), for a restore that did not end them: one by an older
// release, or a chat moved since.
func EndHoldsOfLiveProjects(ctx context.Context, db orm.Context) error {
	return endProjectHolds(ctx, db, `NOT EXISTS (
  SELECT 1 FROM chats c JOIN projects p ON p.id = c.project_id
  WHERE c.id = h.chat_id AND p.delete_after IS NOT NULL)`)
}

// MarkHoldPauseSent records that chatID's run is about to be sent a pause for
// reason, and reports whether to send it: false when the reason no longer
// applies. Written before the pause goes out, so a hold without the time never
// sent one. A later pause for the same hold moves the time on.
func MarkHoldPauseSent(ctx context.Context, db orm.Context, chatID string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE chat_holds SET pause_sent_at = clock_timestamp() WHERE chat_id = ?0 AND ended_at IS NULL`, chatID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("record the pause of a held chat: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// chatHasWorkSQL is whether the chat c has a run that is under way, paused or
// about to start: one queued for its machine, or with the result of a wait.
const chatHasWorkSQL = `(
  c.queued_for_machine_at IS NOT NULL
  OR EXISTS (SELECT 1 FROM workflows w WHERE w.chat_id = c.id AND (w.state IN (1, 2) OR (w.state = 3 AND w.stop_reason = 3)))
  OR EXISTS (SELECT 1 FROM waits x WHERE x.chat_id = c.id AND x.state IN ('open', 'resolved')))`

// ListProjectChatsToHold lists up to limit chats with work whose project is
// scheduled for deletion and that are not held for it: projectID's, or every
// project's when it is "". Only a candidate list: HoldChatOfDeletedProject
// decides.
func ListProjectChatsToHold(ctx context.Context, db orm.Context, projectID string, limit int) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`
SELECT c.id FROM projects p JOIN chats c ON c.project_id = p.id
WHERE p.delete_after IS NOT NULL AND p.purge_started_at IS NULL AND (?0::text = '' OR p.id = ?0::text)
  AND NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = c.id AND h.reason = ?1 AND h.ended_at IS NULL)
  AND `+chatHasWorkSQL+`
ORDER BY c.id LIMIT ?2`, projectID, core.ChatHoldProjectDeleted, orm.Arg(limit)).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the chats to hold: %w", err)
	}
	return ids, nil
}

// ListHeldLiveChats lists up to limit held chats with something that reads
// pending or running, those never sent a pause first: chatID's alone, or every
// chat's when it is "".
func ListHeldLiveChats(ctx context.Context, db orm.Context, chatID string, limit int) ([]core.HeldLiveChat, error) {
	var rows []struct {
		ChatID      string     `bun:"chat_id"`
		UserID      string     `bun:"user_id"`
		WorkflowID  string     `bun:"workflow_id"`
		RunID       string     `bun:"run_id"`
		RootLive    bool       `bun:"root_live"`
		Lasting     bool       `bun:"lasting"`
		PauseSent   *time.Time `bun:"pause_sent"`
		Overdue     bool       `bun:"overdue"`
		SendSettled bool       `bun:"send_settled"`
	}
	if err := db.Bun().NewRaw(`
SELECT c.id AS chat_id, c.user_id, root.id AS workflow_id, COALESCE(c.run_id, '') AS run_id,
  EXISTS (SELECT 1 FROM workflows w WHERE w.id = root.id AND w.state IN (1, 2)) AS root_live,
  held.lasting, held.pause_sent, held.since < now() - interval '10 minutes' AS overdue,
  COALESCE(held.pause_sent < now() - interval '1 minute', true) AS send_settled
FROM (SELECT chat_id, bool_or(ended_at IS NULL) AS lasting, max(pause_sent_at) AS pause_sent,
        COALESCE(min(created_at) FILTER (WHERE ended_at IS NULL), max(ended_at)) AS since
      FROM chat_holds WHERE ?0::text = '' OR chat_id = ?0::text GROUP BY chat_id) held
JOIN chats c ON c.id = held.chat_id
CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(c.workflow_id, ''), c.id) AS id) root
WHERE EXISTS (SELECT 1 FROM workflows w WHERE w.chat_id = c.id AND w.state IN (1, 2))
ORDER BY held.pause_sent NULLS FIRST, c.id LIMIT ?1`, chatID, orm.Arg(limit)).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the held chats that still run: %w", err)
	}
	out := make([]core.HeldLiveChat, len(rows))
	for i, r := range rows {
		out[i] = core.HeldLiveChat{ChatID: r.ChatID, UserID: r.UserID, WorkflowID: r.WorkflowID, RunID: r.RunID,
			RootLive: r.RootLive, Lasting: r.Lasting, Overdue: r.Overdue, SendSettled: r.SendSettled}
		if r.PauseSent != nil {
			out[i].PauseSent = r.PauseSent.UTC()
		}
	}
	return out, nil
}
