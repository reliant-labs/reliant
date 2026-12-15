-- forge:backward-compatible — new table; previous releases never read or write it.

-- Migration: secret_exec_tickets
--
-- One-use authority for one approved run_with_secrets exec: the control plane
-- redeems the ticket (POST /internal/secret-exec/redeem) to learn who approved
-- which command on which machine, then seals the approved secrets to the
-- exec's ephemeral public key. These rows carry digests and a public key,
-- never a secret value or ciphertext.
--
-- approval_id is UNIQUE: one approval mints at most one ticket, ever. The row
-- is kept after it is redeemed or expires, so an activity retry finds the
-- approval spent and fails closed (one approval = one run).
CREATE TABLE secret_exec_tickets (
    id TEXT PRIMARY KEY,
    approval_id TEXT NOT NULL UNIQUE REFERENCES approvals(id) ON DELETE CASCADE,
    chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL CHECK (thread_id <> ''),
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    daemon_id TEXT NOT NULL CHECK (daemon_id <> ''),
    refs_sha256 TEXT NOT NULL CHECK (refs_sha256 ~ '^[0-9a-f]{64}$'),
    argv_sha256 TEXT NOT NULL CHECK (argv_sha256 ~ '^[0-9a-f]{64}$'),
    script_sha256 TEXT NOT NULL DEFAULT '' CHECK (script_sha256 = '' OR script_sha256 ~ '^[0-9a-f]{64}$'),
    recipient_public_key TEXT NOT NULL CHECK (recipient_public_key ~ '^[A-Za-z0-9+/]{43}=$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at TIMESTAMPTZ NOT NULL,
    redeemed_at TIMESTAMPTZ,
    CHECK (expires_at > created_at AND expires_at <= created_at + INTERVAL '1 minute')
);
COMMENT ON TABLE secret_exec_tickets IS 'forge:no-entity';
-- An opaque ticket is transient execution authority: not enumerable by
-- read-only query tools.
COMMENT ON COLUMN secret_exec_tickets.id IS 'forge:secret';
COMMENT ON COLUMN secret_exec_tickets.refs_sha256 IS 'forge:readable — digest of secret references (names), not a value';
COMMENT ON COLUMN secret_exec_tickets.argv_sha256 IS 'forge:readable — digest of the approved command line, not a credential';
COMMENT ON COLUMN secret_exec_tickets.script_sha256 IS 'forge:readable — digest of the approved script file, not a credential';
COMMENT ON COLUMN secret_exec_tickets.recipient_public_key IS 'forge:readable — an ephemeral X25519 public key; the private half never leaves the daemon';
CREATE INDEX secret_exec_tickets_chat_id_idx ON secret_exec_tickets (chat_id);
