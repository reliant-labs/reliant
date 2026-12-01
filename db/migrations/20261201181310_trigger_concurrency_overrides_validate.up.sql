-- forge:backward-compatible — validates 20261201181303's CHECK on existing rows; every existing row holds NULL in the new columns, which passes, and nothing is written.

-- Migration: trigger_concurrency_overrides_validate
-- Created: 2026-12-01T18:13:10Z
--
-- Validates triggers_concurrency_overrides_positive in its own transaction
-- (SHARE UPDATE EXCLUSIVE: reads and writes continue).
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify trigger concurrency override check validated" \
--     "SELECT conname, convalidated FROM pg_constraint WHERE conname = 'triggers_concurrency_overrides_positive'"
--   expects validated (true).
SET LOCAL lock_timeout = '5s';
ALTER TABLE triggers VALIDATE CONSTRAINT triggers_concurrency_overrides_positive;
