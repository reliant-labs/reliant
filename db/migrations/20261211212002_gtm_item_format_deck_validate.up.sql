-- forge:backward-compatible — validates existing rows against the widened format CHECKs 20261211212001_gtm_item_format_deck added NOT VALID; every existing row satisfied the narrower CHECK each replaced, and nothing is written.

-- Migration: gtm_item_format_deck_validate
-- Created: 2026-12-11T09:20:17Z
--
-- Validate the five widened format CHECKs in their own transaction: VALIDATE
-- CONSTRAINT holds SHARE UPDATE EXCLUSIVE, which blocks neither reads nor
-- writes while it scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): every constraint is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm deck format constraints" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_items_format_check', 'gtm_campaigns_planned_formats_known', 'gtm_campaign_templates_default_formats_known', 'gtm_style_guides_scope_ref_shape', 'gtm_draft_feedback_format_check')"
--
-- Rollback: none needed.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_format_check;
ALTER TABLE gtm_campaigns VALIDATE CONSTRAINT gtm_campaigns_planned_formats_known;
ALTER TABLE gtm_campaign_templates VALIDATE CONSTRAINT gtm_campaign_templates_default_formats_known;
ALTER TABLE gtm_style_guides VALIDATE CONSTRAINT gtm_style_guides_scope_ref_shape;
ALTER TABLE gtm_draft_feedback VALIDATE CONSTRAINT gtm_draft_feedback_format_check;
