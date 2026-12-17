-- forge:backward-compatible — a unique partial index over a column only this release writes; every existing row holds '' and is outside it.

-- Migration: gtm_items_idempotency_key_index
-- Created: 2026-12-16T21:42:19Z
--
-- An org holds an item idempotency key once (20261217015847). A save that
-- races another with the same key re-runs and returns the winner's item.
-- CONCURRENTLY cannot run in a transaction block: this is the only
-- statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items idempotency key index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_items_org_id_idempotency_key_key'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_items_org_id_idempotency_key_key.
-- Rollback: keep the index; the previous release never writes the column.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS gtm_items_org_id_idempotency_key_key ON gtm_items (org_id, idempotency_key) WHERE idempotency_key <> '';
