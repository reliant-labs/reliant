// Copyright (c) 2025 Reliant Labs

// This is the custom-query seam for ChatInboxNote (chat_inbox_notes): what a
// chat put in its owner's Inbox when its activity was last announced.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
)

// currentChatInboxNoteSQL is what one chat puts in its owner's Inbox now, as a
// hash (” is nothing): the pending approvals and blocking questions whose run
// can still take the answer, the wait for its machine, its paused root run and
// its open question about the person's own AI account. It follows the per-chat
// branches of listInboxPendingSQL, and may name more than they list (a paused
// run no automation started), never less.
//
// Async questions are left out: their coming and going is announced where they
// are written. So are launch failures, which have no chat.
const currentChatInboxNoteSQL = `
SELECT COALESCE((
    SELECT md5(string_agg(i.key, ',' ORDER BY i.key)) FROM (
        SELECT g.kind || ':' || g.id AS key FROM pending_input_gates g
        WHERE g.chat_id = c.id
          AND (g.run_state = 3 AND g.run_stop_reason IN (1, 4)) IS NOT TRUE
          AND (rw.state = 3 AND rw.stop_reason IN (1, 4)) IS NOT TRUE
        UNION ALL
        SELECT 'machine:' || extract(epoch FROM c.daemon_blocked_at)::text
        WHERE c.daemon_blocked_at IS NOT NULL AND rw.state = 2
        UNION ALL
        SELECT 'paused' WHERE rw.state = 3 AND rw.stop_reason = 3
        UNION ALL
        SELECT 'funding:' || extract(epoch FROM f.asked_at)::text FROM chat_personal_funding f
        WHERE f.chat_id = c.id AND f.state = 'asked'
    ) i), '')
FROM chats c
LEFT JOIN workflows rw ON rw.id = c.workflow_id
WHERE c.id = $1 AND c.state IS DISTINCT FROM 3`

// StartChatInboxNote records that the new chat chatID has nothing in its
// owner's Inbox, so its first announcement does not look like a change. It runs
// in the transaction that creates the chat.
func StartChatInboxNote(ctx context.Context, db orm.Context, chatID string) error {
	if _, err := db.Exec(ctx, `INSERT INTO chat_inbox_notes (chat_id, note) VALUES ($1, '') ON CONFLICT (chat_id) DO NOTHING`, chatID); err != nil {
		return fmt.Errorf("failed to start the chat's inbox note: %w", err)
	}
	return nil
}

// RefreshChatInboxNote brings chatID's note up to date and reports whether it
// moved: whether the chat's items in its owner's Inbox changed since the
// note's last update. A chat with no note moved: what it last announced is
// unknown, and one read too many is better than a change nobody hears of.
//
// The caller holds the owner's sequence lock (AllocateUpdateSequence), so two
// updates of one chat never interleave.
func RefreshChatInboxNote(ctx context.Context, db orm.Context, chatID string) (moved bool, err error) {
	var note string
	err = db.QueryRow(ctx, currentChatInboxNoteSQL, chatID).Scan(&note)
	if err != nil && !errors.Is(err, sql.ErrNoRows) { // no row: archived, so nothing
		return false, fmt.Errorf("failed to read what the chat has in the inbox: %w", err)
	}
	var written string
	err = db.QueryRow(ctx, `INSERT INTO chat_inbox_notes AS n (chat_id, note) VALUES ($1, $2)
ON CONFLICT (chat_id) DO UPDATE SET note = EXCLUDED.note, updated_at = now() WHERE n.note <> EXCLUDED.note
RETURNING n.chat_id`, chatID, note).Scan(&written)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // the same note
	}
	if err != nil {
		return false, fmt.Errorf("failed to write the chat's inbox note: %w", err)
	}
	return true, nil
}

// ForgetChatInboxNote drops chatID's note, so its next update reports a move. It
// needs no lock: a note written meanwhile and dropped costs one read too many.
func ForgetChatInboxNote(ctx context.Context, db orm.Context, chatID string) error {
	if _, err := db.Exec(ctx, `DELETE FROM chat_inbox_notes WHERE chat_id = $1`, chatID); err != nil {
		return fmt.Errorf("failed to drop the chat's inbox note: %w", err)
	}
	return nil
}
