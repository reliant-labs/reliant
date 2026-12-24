-- forge:backward-compatible — no statement of the previous release filters or orders user_updates by entity_type or entity_id, so none reads this index.
-- forge:lock-timeout 2s — reads and writes of user_updates queue behind the drop while it waits; above deadlock_timeout (1s), so it can cancel an autovacuum in its way

-- Migration: drop_user_updates_entity_index
--
-- idx_user_updates_entity (entity_type, entity_id) has no reader: the ledger is
-- read by user (the replay) and deleted by user, project, worktree and chat,
-- and its foreign keys are on the last three. In prod (2026-12-24) it was 47MB,
-- written on every user update, and scanned 4 times since 2026-09-02.
--
-- Not CONCURRENTLY, on purpose. The api-server runs this at boot, and the
-- migrator does not retry a concurrent drop: one that times out leaves the index
-- INVALID and the schema dirty, which no api-server starts on until a person
-- repairs it. A plain drop rolls back whole, so it is tried five times, and
-- again when the pod restarts. The price is a pause of at most 2s a try for
-- statements on this table.
--
-- Undo by recreating the index CONCURRENTLY in a new migration, as
-- dev-docs/redundant-index-drop-rollout.md describes.
DROP INDEX IF EXISTS public.idx_user_updates_entity;
