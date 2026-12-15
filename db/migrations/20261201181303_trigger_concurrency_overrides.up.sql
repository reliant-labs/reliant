-- forge:backward-compatible — three new nullable columns on triggers with a NOT VALID CHECK (validated in 20261201181310_trigger_concurrency_overrides_validate); the previous release never names them, its inserts leave them NULL (the workflow's caps, today's behaviour), and its reads select named columns.

-- Migration: trigger_concurrency_overrides
-- Created: 2026-12-01T18:13:03Z
--
-- Per-activation concurrency caps (feature request 3e5ef2be). An activation
-- (a triggers row) may override the caps of its workflow's `concurrency:`
-- block: max_running, max_running_per_key and per_member. NULL is the
-- workflow's value; a set value replaces it for this activation only. An
-- activation with any of them set runs in its own capacity pool, separate
-- from the workflow's shared one: its trigger_events carry
-- capacity_workflow_ref '<workflow ref>#activation:<trigger id>'
-- (store.ActivationCapacityPool), so trigger_events does not change.
--
-- The CHECK is added NOT VALID (every existing row is NULL and passes) and
-- validated in its own transaction by the next migration. lock_timeout bounds
-- the wait behind a long transaction.
--
-- Rollback: none needed. The previous release ignores the columns, and its
-- fires put every activation back in the workflow's shared pool (a firing
-- still waiting in an activation's pool then settles skipped, "queued
-- workflow capacity scope changed", as for any scope it no longer computes).
SET LOCAL lock_timeout = '5s';
ALTER TABLE triggers
    ADD COLUMN concurrency_max_running integer,
    ADD COLUMN concurrency_max_running_per_key integer,
    ADD COLUMN concurrency_per_member integer,
    ADD CONSTRAINT triggers_concurrency_overrides_positive CHECK (
        (concurrency_max_running IS NULL OR concurrency_max_running > 0)
        AND (concurrency_max_running_per_key IS NULL OR concurrency_max_running_per_key > 0)
        AND (concurrency_per_member IS NULL OR concurrency_per_member > 0)
    ) NOT VALID;
