-- forge:backward-compatible — one new nullable column on gtm_items with no default (a catalog change) and a NOT VALID CHECK on it (validated in 20261225095003_gtm_items_reviewer_validate); the previous release never names it, its inserts leave it NULL, and its reads select named columns.

-- Migration: gtm_items_reviewer
-- Created: 2026-12-25T07:36:59Z
--
-- Who reviews an item: the user id of a member of its org. An email with a
-- reviewer is approved and sent by that person only (internal/gtm,
-- reviewer.go). NULL for none: every item saved before this column, which
-- nothing backfills (who owns those is a person's decision).
--
-- It has no foreign key: users and memberships live in control-plane. A
-- reviewer who has left the org is read as none.
--
-- The CHECK is added NOT VALID, so gtm_items' ACCESS EXCLUSIVE lock is held
-- for the catalog change only, never for a scan. lock_timeout bounds the
-- wait behind a long transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the column is there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items reviewer" \
--     "SELECT count(*) FILTER (WHERE reviewer_user_id IS NOT NULL) FROM gtm_items"
--
-- Rollback: none needed. The previous release never names the column; it
-- stays in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items ADD COLUMN reviewer_user_id TEXT;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_reviewer_user_id_set
    CHECK (reviewer_user_id <> '' AND length(reviewer_user_id) <= 200) NOT VALID;
