-- forge:backward-compatible — an additive partial unique index over a column the previous release never writes (every row holds ''), so none of its writes can violate it.

-- Migration: gtm_utm_campaign_key_index
-- Created: 2026-12-11T08:08:59Z
--
-- A campaign's utm_campaign key (20261211175804_gtm_utm_tagging) is unique in
-- its org once set. Built outside the expand migration's ALTER TABLE lock,
-- without blocking writes. CONCURRENTLY cannot run in a transaction block:
-- this is the only statement.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm campaigns utm_campaign index" \
--     "SELECT indisvalid FROM pg_index WHERE indexrelid = 'gtm_campaigns_org_id_utm_campaign_key'::regclass"
-- An interrupted build can leave an INVALID index. Before retrying, drop it
-- with DROP INDEX CONCURRENTLY gtm_campaigns_org_id_utm_campaign_key.
-- Rollback: keep the index; the previous release never writes the column.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS gtm_campaigns_org_id_utm_campaign_key ON gtm_campaigns (org_id, utm_campaign) WHERE utm_campaign <> '';
