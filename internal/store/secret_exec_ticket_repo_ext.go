package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// execApprovedByChatOwner holds when approval a (of chat c) was approved by
// the person who owns c, on its card or ahead of time through their own
// approvals setting (core.StandingApproval): a tool-call approval, APPROVED (the system only ever closes
// a card as expired or cancelled), decided by the owner (a NULL decided_by on
// a decided row means the owner), not an engine end user's decision, in a
// chat with no engine end user behind it (ownerChatSQL) that is not archived.
const execApprovedByChatOwner = `
 a.approval_type=3 AND a.status=2 AND a.resolved_at IS NOT NULL
 AND (a.decided_by IS NULL OR a.decided_by=c.user_id)
 AND strpos(COALESCE(a.metadata,''), '"engine_decision"')=0
 AND ` + ownerChatSQL + ` AND c.state IS DISTINCT FROM 3`

// CreateSecretExecTicket mints the ticket for an approval the chat's owner
// approved, on one of the owner's daemons. Owner and chat come from the
// approval's row, never from the caller. False is a denial: the approval is
// not approved by its chat's owner, or it already has a ticket (approval_id is
// UNIQUE and the row outlives its use, so a retry can never mint again).
func CreateSecretExecTicket(ctx context.Context, db orm.Context, t core.SecretExecTicket) (bool, error) {
	result, err := db.Bun().NewRaw(`
 INSERT INTO secret_exec_tickets
 (id,approval_id,chat_id,thread_id,owner_user_id,daemon_id,refs_sha256,argv_sha256,script_sha256,recipient_public_key,created_at,expires_at)
 SELECT ?,a.id,c.id,?,c.user_id,d.id,?,?,?,?,CURRENT_TIMESTAMP,?
 FROM approvals a JOIN chats c ON c.id=a.chat_id
 JOIN daemons d ON d.id=? AND d.user_id=c.user_id
 WHERE a.id=? AND a.chat_id=? AND c.user_id=?
 AND (a.thread_id IS NULL OR a.thread_id=?)
 AND `+execApprovedByChatOwner+`
 AND ? > CURRENT_TIMESTAMP AND ? <= CURRENT_TIMESTAMP + INTERVAL '1 minute'
 ON CONFLICT DO NOTHING`,
		t.ID, t.ThreadID, t.RefsSHA256, t.ArgvSHA256, t.ScriptSHA256, t.RecipientPublicKey, t.ExpiresAt,
		t.DaemonID, t.ApprovalID, t.ChatID, t.OwnerUserID, t.ThreadID, t.ExpiresAt, t.ExpiresAt).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// SecretExecTicketIssued reports whether approvalID already has a ticket,
// redeemed, expired or not: the approval has been spent.
func SecretExecTicketIssued(ctx context.Context, db orm.Context, approvalID string) (bool, error) {
	var issued bool
	err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM secret_exec_tickets WHERE approval_id=?)`, approvalID).Scan(ctx, &issued)
	return issued, err
}

// RedeemSecretExecTicket atomically consumes an unexpired, unredeemed ticket
// whose digests both match, while its approval is still approved by the
// chat's owner and the daemon is still the owner's. Nil is a denial; a digest
// mismatch never consumes the ticket.
func RedeemSecretExecTicket(ctx context.Context, db orm.Context, id, refsSHA256, argvSHA256 string) (*core.SecretExecTicket, error) {
	var ticket core.SecretExecTicket
	err := db.Bun().NewRaw(`
 UPDATE secret_exec_tickets t SET redeemed_at=CURRENT_TIMESTAMP
 FROM approvals a JOIN chats c ON c.id=a.chat_id
 WHERE t.id=? AND t.refs_sha256=? AND t.argv_sha256=?
 AND t.redeemed_at IS NULL AND t.expires_at>CURRENT_TIMESTAMP
 AND a.id=t.approval_id AND c.id=t.chat_id AND c.user_id=t.owner_user_id
 AND (a.thread_id IS NULL OR a.thread_id=t.thread_id)
 AND `+execApprovedByChatOwner+`
 AND EXISTS (SELECT 1 FROM daemons d WHERE d.id=t.daemon_id AND d.user_id=t.owner_user_id)
 RETURNING t.id, t.approval_id, t.chat_id, t.thread_id, t.owner_user_id, t.daemon_id,
 t.refs_sha256, t.argv_sha256, t.script_sha256, t.recipient_public_key,
 t.created_at, t.expires_at, t.redeemed_at`, id, refsSHA256, argvSHA256).Scan(ctx, &ticket)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ticket, nil
}
