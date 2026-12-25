-- forge:backward-compatible — validates existing rows against the CHECK 20261225095002_gtm_items_reviewer added NOT VALID; every existing row holds NULL, which it admits, and nothing is written.

-- Migration: gtm_items_reviewer_validate
-- Created: 2026-12-25T07:36:59Z
--
-- Validate the reviewer CHECK in its own transaction: VALIDATE CONSTRAINT
-- holds SHARE UPDATE EXCLUSIVE, which blocks neither reads nor writes while
-- it scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): the constraint is validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items reviewer constraint" \
--     "SELECT convalidated FROM pg_constraint WHERE conname = 'gtm_items_reviewer_user_id_set'"
--
-- Rollback: none needed. The previous release's inserts leave the column
-- NULL, which the constraint admits.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_reviewer_user_id_set;
