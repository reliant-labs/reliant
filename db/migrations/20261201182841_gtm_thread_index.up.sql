-- forge:backward-compatible — an additive index changes no results; the previous release ignores it.

-- Migration: gtm_thread_index
-- Created: 2026-12-01T18:28:41Z
--
-- Build outside the expand migration's ALTER TABLE lock, without blocking writes.
-- CONCURRENTLY cannot run in a transaction block: this is the only statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm thread index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_items_org_id_gmail_thread_id_idx'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_items_org_id_gmail_thread_id_idx.
-- Rollback: keep the index; the previous release ignores it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS gtm_items_org_id_gmail_thread_id_idx ON gtm_items (org_id, gmail_thread_id) WHERE gmail_thread_id <> '';

