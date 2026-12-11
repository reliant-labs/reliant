-- forge:backward-compatible — an additive index changes no results; the previous release ignores it.

-- Migration: gtm_items_event_id_index
-- Created: 2026-12-10T17:16:36Z
--
-- An event's items (20261210171632_gtm_items_event_id): GetEvent's linked
-- items, ListItems' event_id filter, and the foreign key's SET NULL. Built
-- outside the expand migration's ALTER TABLE lock, without blocking writes.
-- CONCURRENTLY cannot run in a transaction block: this is the only
-- statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items event_id index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_items_org_id_event_id_idx'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_items_org_id_event_id_idx.
-- Rollback: keep the index; the previous release ignores it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS gtm_items_org_id_event_id_idx ON gtm_items (org_id, event_id) WHERE event_id IS NOT NULL;
