-- forge:backward-compatible — validates existing rows against the CHECKs 20261212055251_gtm_items_sent_via added NOT VALID; every existing row holds the column default and satisfied the stricter CHECK they replace, and nothing is written.

-- Migration: gtm_items_sent_via_validate
-- Created: 2026-12-11T04:59:11Z
--
-- Validate gtm_items_sent_via_known and gtm_items_sent_has_record_v2 in
-- their own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE,
-- which blocks neither reads nor writes while it scans. lock_timeout bounds
-- the wait.
--
-- Post-deploy verification (prod): both constraints are validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_items sent_via constraints" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_items_sent_via_known', 'gtm_items_sent_has_record_v2')"
--
-- Rollback: none needed. The previous release never names the column; its
-- inserts take the default, which both constraints admit.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_sent_via_known;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_sent_has_record_v2;
