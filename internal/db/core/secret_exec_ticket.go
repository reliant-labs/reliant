package core

import "time"

// SecretExecTicket is one-use authority for one approved run_with_secrets
// exec: approval ApprovalID, in chat ChatID (owned by OwnerUserID), for the
// command whose digests it carries, on daemon DaemonID, sealed to
// RecipientPublicKey. It holds no secret value.
type SecretExecTicket struct {
	ID                 string     `bun:"id"`
	ApprovalID         string     `bun:"approval_id"`
	ChatID             string     `bun:"chat_id"`
	ThreadID           string     `bun:"thread_id"`
	OwnerUserID        string     `bun:"owner_user_id"`
	DaemonID           string     `bun:"daemon_id"`
	RefsSHA256         string     `bun:"refs_sha256"`
	ArgvSHA256         string     `bun:"argv_sha256"`
	ScriptSHA256       string     `bun:"script_sha256"`
	RecipientPublicKey string     `bun:"recipient_public_key"`
	CreatedAt          time.Time  `bun:"created_at"`
	ExpiresAt          time.Time  `bun:"expires_at"`
	RedeemedAt         *time.Time `bun:"redeemed_at"`
}
