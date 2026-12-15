-- forge:backward-compatible — validates existing rows against the constraints 20261203110000_gtm_follow_ups added NOT VALID; every existing row holds NULL in the new columns, which they admit, and nothing is written.

-- Migration: gtm_follow_ups_validate
-- Created: 2026-12-03T11:00:02Z
--
-- Validate the foreign key and CHECKs 20261203110000_gtm_follow_ups added
-- NOT VALID, in their own transaction: VALIDATE CONSTRAINT holds SHARE
-- UPDATE EXCLUSIVE, which blocks neither reads nor writes of gtm_items
-- while it scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): every constraint is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm follow-ups" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_items_follow_up_same_org_fkey', 'gtm_items_follow_up_has_days', 'gtm_items_follow_up_after_days_range', 'gtm_items_follow_up_not_self', 'gtm_items_follow_up_is_email', 'gtm_items_publish_pr_url_http')"
--
-- Rollback: none needed. The previous release never names the columns;
-- its inserts leave them NULL (in_thread its default), which every
-- constraint admits.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_follow_up_same_org_fkey;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_follow_up_has_days;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_follow_up_after_days_range;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_follow_up_not_self;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_follow_up_is_email;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_publish_pr_url_http;
