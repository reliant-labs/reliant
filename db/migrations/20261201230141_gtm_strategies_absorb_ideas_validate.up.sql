-- forge:backward-compatible — validates the existing gtm_strategies rows against the CHECKs 20261201230139 added NOT VALID; every existing row holds the column defaults or a copied idea's already-checked values, and nothing is written.

-- Migration: gtm_strategies_absorb_ideas_validate
-- Created: 2026-12-01T23:01:40Z
--
-- 20261201230139_gtm_strategies_absorb_ideas added gtm_strategies' evidence,
-- source, tailor_answers and widened status CHECKs NOT VALID. Validate them
-- here, in their own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE
-- EXCLUSIVE, which does not block reads or writes while it scans.
--
-- Every row from before 20261201230139 carries the new columns' defaults
-- ('[]', 'GTM_STRATEGY_SOURCE_HUMAN') and a status the old CHECK admitted
-- (all still admitted); every idea 20261201230140 or the write-through
-- trigger copied carries values gtm_ideas' own CHECKs (the same expressions)
-- admitted, and a mapped status. So each constraint holds. A failed VALIDATE fails this migration and the deploy, and
-- leaves the NOT VALID constraints enforcing new and updated rows.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_strategies CHECKs validated" \
--     "SELECT conname, convalidated FROM pg_constraint WHERE conrelid = 'public.gtm_strategies'::regclass AND contype = 'c' ORDER BY conname"
--   (every row convalidated = true)
--
-- Rollback: none needed; nothing is written.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_strategies VALIDATE CONSTRAINT gtm_strategies_evidence_array;
ALTER TABLE gtm_strategies VALIDATE CONSTRAINT gtm_strategies_source_known;
ALTER TABLE gtm_strategies VALIDATE CONSTRAINT gtm_strategies_tailor_answers_array;
ALTER TABLE gtm_strategies VALIDATE CONSTRAINT gtm_strategies_tailor_answers_shape;
ALTER TABLE gtm_strategies VALIDATE CONSTRAINT gtm_strategies_status_check;
