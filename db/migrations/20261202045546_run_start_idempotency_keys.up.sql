-- forge:backward-compatible — a new table only RunService.StartRun's idempotency_key reads and writes; older releases never touch it.

-- One row per (caller, idempotency_key) a StartRun named (internal/runstart).
-- The key is bound to a result once run_id is set; until then claimed_until is
-- the lease of the start in flight (NULL when none is). A key expires 24 hours
-- after created_at, the moment it (re)bound; generation is minted at each
-- (re)bind and seeds the client_message_id the start delegates with, so a retry
-- of a crashed attempt lands on the chat that attempt created.
CREATE TABLE IF NOT EXISTS run_start_idempotency_keys (
    user_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL CHECK (length(idempotency_key) > 0 AND octet_length(idempotency_key) <= 1024),
    request_hash TEXT NOT NULL,
    generation TEXT NOT NULL,
    run_id TEXT,
    claimed_until TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, idempotency_key)
);
COMMENT ON TABLE run_start_idempotency_keys IS 'forge:no-entity';
COMMENT ON COLUMN run_start_idempotency_keys.request_hash IS 'forge:readable hex SHA-256 of the StartRun request a key was used with, a content hash compared on retry, not a credential';
CREATE INDEX IF NOT EXISTS run_start_idempotency_keys_created_at ON run_start_idempotency_keys (created_at);
