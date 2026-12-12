package secretexec

import (
	"context"
	"errors"
	"time"
)

// RedeemPath is reliant's internal route the control plane redeems a ticket
// on, authenticated by the internal-service JWT.
const RedeemPath = "/internal/secret-exec/redeem"

// RedeemRequest names the exact authority the control plane intends to
// consume: the ticket, and the digests of the refs and command it was asked
// to resolve for.
type RedeemRequest struct {
	TicketID   string `json:"ticket_id"`
	RefsSHA256 string `json:"refs_sha256"`
	ArgvSHA256 string `json:"argv_sha256"`
}

// Metadata is the trusted identity of one approved exec, read from the
// ticket, its approval and its chat. ApproverUserID is the chat owner who
// approved it: the managed subject id, as hosted HTTP's owner_user_id.
type Metadata struct {
	ApproverUserID     string    `json:"approver_user_id"`
	ApprovalID         string    `json:"approval_id"`
	ChatID             string    `json:"chat_id"`
	ThreadID           string    `json:"thread_id"`
	DaemonID           string    `json:"daemon_id"`
	RefsSHA256         string    `json:"refs_sha256"`
	ArgvSHA256         string    `json:"argv_sha256"`
	ScriptSHA256       string    `json:"script_sha256"`
	RecipientPublicKey string    `json:"recipient_public_key"`
	ExpiresAt          time.Time `json:"expires_at"`
}

var errDenied = errors.New("secret exec ticket denied")

// Redeem atomically consumes an exact, unexpired ticket and returns its
// trusted metadata. Authentication belongs to the transport before this call.
// Denials are indistinguishable, and a digest mismatch never consumes the
// ticket. The database rechecks the approval and chat at consume time.
func Redeem(ctx context.Context, store Store, req RedeemRequest) (*Metadata, error) {
	if req.TicketID == "" || len(req.TicketID) > 256 || !isDigest(req.RefsSHA256) || !isDigest(req.ArgvSHA256) {
		return nil, errDenied
	}
	if ctx.Err() != nil {
		return nil, errDenied
	}
	t, err := store.RedeemSecretExecTicket(ctx, req.TicketID, req.RefsSHA256, req.ArgvSHA256)
	if err != nil {
		return nil, errors.New("secret exec ticket redemption unavailable")
	}
	if t == nil || !t.ExpiresAt.After(time.Now()) {
		return nil, errDenied
	}
	return &Metadata{
		ApproverUserID: t.OwnerUserID, ApprovalID: t.ApprovalID, ChatID: t.ChatID, ThreadID: t.ThreadID,
		DaemonID: t.DaemonID, RefsSHA256: t.RefsSHA256, ArgvSHA256: t.ArgvSHA256, ScriptSHA256: t.ScriptSHA256,
		RecipientPublicKey: t.RecipientPublicKey, ExpiresAt: t.ExpiresAt.UTC(),
	}, nil
}
