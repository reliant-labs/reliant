-- forge:backward-compatible — validates existing rows against the CHECKs 20261211175804_gtm_utm_tagging added NOT VALID; every existing row holds the column defaults, which they admit, and nothing is written.

-- Migration: gtm_utm_tagging_validate
-- Created: 2026-12-11T08:09:03Z
--
-- Validate the UTM CHECKs in their own transaction: VALIDATE CONSTRAINT holds
-- SHARE UPDATE EXCLUSIVE, which blocks neither reads nor writes while it
-- scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): every constraint is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm utm constraints" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_campaigns_utm_campaign_slug', 'gtm_channels_utm_source_slug', 'gtm_channels_utm_medium_slug', 'gtm_items_utm_tagging_known', 'gtm_org_settings_utm_skip_channel_types_slugs', 'gtm_org_settings_utm_email_content_known')"
--
-- Rollback: none needed. The previous release never names the columns; its
-- inserts leave them at their defaults, which every constraint admits.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_campaigns VALIDATE CONSTRAINT gtm_campaigns_utm_campaign_slug;
ALTER TABLE gtm_channels VALIDATE CONSTRAINT gtm_channels_utm_source_slug;
ALTER TABLE gtm_channels VALIDATE CONSTRAINT gtm_channels_utm_medium_slug;
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_utm_tagging_known;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_utm_skip_channel_types_slugs;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_utm_email_content_known;
