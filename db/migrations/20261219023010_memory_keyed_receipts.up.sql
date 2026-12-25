-- forge:backward-compatible — additive receipts; existing memory rows and readers are unchanged.

-- Multiple successful executions can renew one fact. Keep every execution's
-- outcome, even after the fact is superseded, so a retry cannot rewind state.
CREATE TABLE memory_keyed_receipts (
    owner_user_id text NOT NULL,
    idempotency_key text NOT NULL,
    memory_id text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    PRIMARY KEY (owner_user_id, idempotency_key)
);

