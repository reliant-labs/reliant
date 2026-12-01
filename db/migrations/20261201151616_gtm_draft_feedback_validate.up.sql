-- forge:backward-compatible — validates existing rows against the CHECK 20261201151615_gtm_draft_feedback added NOT VALID; every existing row holds the column's default, 0, which it admits, and nothing is written.

-- Migration: gtm_draft_feedback_validate
-- Created: 2026-12-01T15:16:16Z
--
-- Validate gtm_items_style_version_nonnegative, which
-- 20261201151615_gtm_draft_feedback added NOT VALID, in its own transaction:
-- VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE, which blocks neither
-- reads nor writes of gtm_items while it scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): the CHECK is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm draft feedback" \
--     "SELECT convalidated FROM pg_constraint WHERE conname = 'gtm_items_style_version_nonnegative'"
--
-- Rollback: none needed. The previous release never names style_version;
-- its inserts get the default, 0, which the CHECK admits.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_style_version_nonnegative;
