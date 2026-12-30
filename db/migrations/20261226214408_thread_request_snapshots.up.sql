-- forge:backward-compatible — adds a new table the previous release never reads or writes.

-- Migration: thread_request_snapshots
-- Created: 2026-12-26T21:44:09Z
--
-- What each thread's last served turn asked its provider for: the call_llm
-- node's arguments and the run facts that shaped the request, as JSON
-- (handlers.turnSnapshot). A compaction repeats that request with one summary
-- instruction at the end, so it reads the thread's prompt cache; the compact
-- node itself knows none of this. It holds no credential and no token.
--
-- snapshot is text, not jsonb: a prompt may hold \u0000, which jsonb refuses.
-- turn_at is when the turn was dispatched, so a late retry of an older turn
-- never replaces a newer one. The row goes with the thread (ON DELETE CASCADE).
--
-- Post-deploy verification (prod): the table exists and fills as threads take
-- turns:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify thread_request_snapshots" "SELECT count(*) FROM thread_request_snapshots"
--
-- Rollback: none needed. The previous release never names the table; it stays
-- in place, unread.
CREATE TABLE thread_request_snapshots (
    thread_id  text NOT NULL PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    snapshot   text NOT NULL,
    turn_at    timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
