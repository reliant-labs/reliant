-- forge:backward-compatible — an additive, non-unique partial index over daemons.machine_fingerprint, which the previous release neither reads nor writes.

-- Migration: daemons_machine_fingerprint_index
--
-- Serves the fingerprint lookup of a re-registering self-hosted daemon
-- (20261216162706_daemons_machine_fingerprint), always scoped to one owner.
-- Built outside the column migration's transaction, without blocking writes
-- to daemons. CONCURRENTLY cannot run in a transaction block: this is the
-- only statement (internal/db/SCHEMA.md).
--
-- The index is not unique and no code relies on it for correctness: until
-- the build finishes the lookup is a plain filtered scan of the owner's rows.
--
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY idx_daemons_user_machine_fingerprint.
-- Rollback: keep the index; the previous release never writes the column.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_daemons_user_machine_fingerprint
    ON daemons (user_id, machine_fingerprint)
    WHERE machine_fingerprint IS NOT NULL;
