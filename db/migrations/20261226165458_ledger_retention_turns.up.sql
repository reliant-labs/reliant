-- forge:backward-compatible — a new table only this release reads and writes; the previous release never touches it, so after a rollback it is simply left unread.

-- Migration: ledger_retention_turns
--
-- Ledger retention (internal/retention) ran on every worker at once, and the
-- only way to stop it was a deploy. This row is both answers: which worker
-- has the turn, and whether a person stopped it (`reliant db retention stop`).
-- The worker renews its turn and reads the stop before every batch.
--
-- A row and not a session-level advisory lock: the worker's connections go
-- through a transaction-pooling PgBouncer, which cannot keep one.
CREATE TABLE ledger_retention_turns (
    name text PRIMARY KEY,
    holder text NOT NULL DEFAULT '',
    held_until timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    stopped_at timestamp with time zone,
    stopped_reason text NOT NULL DEFAULT '',
    updated_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE ledger_retention_turns IS
    'Which worker may run ledger retention, and whether a person stopped it. One row.';
COMMENT ON COLUMN ledger_retention_turns.holder IS
    'The worker process that has the turn until held_until; past it any worker may take it.';
COMMENT ON COLUMN ledger_retention_turns.stopped_at IS
    'Set while a person has ledger retention stopped; no worker may take or renew the turn.';
