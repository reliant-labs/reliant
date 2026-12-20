-- forge:backward-compatible — validates 20261220061419's CHECK on existing rows; every existing row holds NULL in the new columns, which passes, and nothing is written.

-- Migration: trigger_rate_limit_override_validate
-- Created: 2026-12-20T06:14:31Z
--
-- Validates triggers_rate_limit_override_bounds in its own transaction
-- (SHARE UPDATE EXCLUSIVE: reads and writes continue).
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify trigger rate limit override check validated" \
--     "SELECT conname, convalidated FROM pg_constraint WHERE conname = 'triggers_rate_limit_override_bounds'"
--   expects validated (true).
SET LOCAL lock_timeout = '5s';
ALTER TABLE triggers VALIDATE CONSTRAINT triggers_rate_limit_override_bounds;
