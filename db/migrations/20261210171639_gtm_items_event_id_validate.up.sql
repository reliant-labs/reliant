-- forge:backward-compatible — validates existing rows against the constraints 20261210171629_gtm_events and 20261210171632_gtm_items_event_id added NOT VALID; every existing row holds NULL or the column default, which they admit, and nothing is written.

-- Migration: gtm_items_event_id_validate
-- Created: 2026-12-10T17:16:39Z
--
-- Validate gtm_items' event foreign key and gtm_org_settings' event
-- preference CHECKs, in their own transaction: VALIDATE CONSTRAINT holds
-- SHARE UPDATE EXCLUSIVE, which blocks neither reads nor writes while it
-- scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): every constraint is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm events constraints" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_items_event_same_org_fkey', 'gtm_org_settings_event_home_label_len', 'gtm_org_settings_event_home_cities_len', 'gtm_org_settings_event_home_point', 'gtm_org_settings_event_home_radius', 'gtm_org_settings_event_home_time_zone_len', 'gtm_org_settings_event_elsewhere_rule_len', 'gtm_org_settings_event_flagships_len', 'gtm_org_settings_event_topics_len')"
--
-- Rollback: none needed. The previous release never names the columns; its
-- inserts leave them NULL or their defaults, which every constraint admits.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_event_same_org_fkey;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_home_label_len;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_home_cities_len;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_home_point;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_home_radius;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_home_time_zone_len;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_elsewhere_rule_len;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_flagships_len;
ALTER TABLE gtm_org_settings VALIDATE CONSTRAINT gtm_org_settings_event_topics_len;
