-- forge:backward-compatible — an additive index changes no results; the previous release ignores it.

-- Migration: gtm_follow_ups_index
-- Created: 2026-12-03T11:00:01Z
--
-- An email's follow-ups (20261203110000_gtm_follow_ups): scheduled at its
-- send, paused on a reply, ListItems' follow_up_of filter, and the foreign
-- key's SET NULL. Built outside the expand migration's ALTER TABLE lock,
-- without blocking writes. CONCURRENTLY cannot run in a transaction block:
-- this is the only statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm follow-ups index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_items_org_id_follow_up_of_item_id_idx'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_items_org_id_follow_up_of_item_id_idx.
-- Rollback: keep the index; the previous release ignores it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS gtm_items_org_id_follow_up_of_item_id_idx ON gtm_items (org_id, follow_up_of_item_id) WHERE follow_up_of_item_id IS NOT NULL;
