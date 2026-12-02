-- forge:backward-compatible — validates the check on new columns the previous release never names; its defaults satisfy it.

-- Migration: gtm_thread_validate
-- Created: 2026-12-01T18:28:58Z
--
-- Validate separately from ADD COLUMN so the table scan does not retain the
-- expand migration's exclusive lock. VALIDATE permits ordinary reads/writes.
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm thread constraint" \
--     "SELECT convalidated FROM pg_constraint WHERE conrelid = 'gtm_items'::regclass AND conname = 'gtm_items_response_dismissed_together'"
-- Rollback: keep the constraint; the previous release's defaults satisfy it.
ALTER TABLE gtm_items VALIDATE CONSTRAINT gtm_items_response_dismissed_together;

