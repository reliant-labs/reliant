-- forge:backward-compatible — a partial index over a column that is NULL on every row the previous release writes.

-- Migration: gtm_items_reviewer_index
-- Created: 2026-12-25T06:10:10Z
--
-- The orgs where a person reviews something, asked on every Inbox read with
-- no org named (store.ListGtmReviewOrgIDs).
-- CONCURRENTLY cannot run in a transaction block: this is the only
-- statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items reviewer index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_items_reviewer_user_id_org_id_idx'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_items_reviewer_user_id_org_id_idx.
-- Rollback: keep the index; the previous release never reads the column.
CREATE INDEX CONCURRENTLY IF NOT EXISTS gtm_items_reviewer_user_id_org_id_idx ON gtm_items (reviewer_user_id, org_id) WHERE reviewer_user_id IS NOT NULL;
