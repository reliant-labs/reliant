-- forge:backward-compatible — additive boolean with a false default; old inserts and all existing items retain legacy authorization. Previous releases ignore the column.
-- Explicit reviewer assignment opts into enforcement permanently, even after
-- unassignment or departure. NULL reviewer alone is never evidence of legacy eligibility.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_items ADD COLUMN reviewer_enforced BOOLEAN NOT NULL DEFAULT FALSE;

