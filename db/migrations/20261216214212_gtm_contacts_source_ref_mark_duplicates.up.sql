-- forge:backward-compatible — sets the new source_ref_duplicate_of column on the later rows of a source key several contacts share; the previous release never names the column, and no row is merged, deleted or otherwise changed.

-- Migration: gtm_contacts_source_ref_mark_duplicates
-- Created: 2026-12-16T21:42:12Z
--
-- Unique prospect source keys, step 2 of 3 (step 1, 20261216180823, added
-- the column; step 3, 20261216214219, builds the unique index over the
-- unmarked rows). Every contact but the oldest of a shared (org_id, source,
-- source_ref), by created_at then id, gets the oldest one's id. Keys are
-- partitioned by org, so one org's contact never marks another's.
--
-- Its own transaction, apart from the ALTER: no table lock is taken beyond
-- the row locks of the rows it marks, so reads and writes of every other
-- contact go on while it runs. It touches only duplicates, and GTM is on for
-- one org, so the set is small. It is idempotent: a marked row is not
-- matched again, which makes it the manual re-run step 3's notes name.
--
-- Post-deploy verification (prod): the duplicates found, per org:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "gtm contacts source_ref duplicates" \
--     "SELECT org_id, source, count(*) FROM gtm_contacts WHERE source_ref_duplicate_of IS NOT NULL GROUP BY 1, 2"
--
-- Rollback: none needed. The previous release never names the column.
SET LOCAL lock_timeout = '5s';

UPDATE gtm_contacts c
SET source_ref_duplicate_of = d.first_id
FROM (
    SELECT id, first_value(id) OVER (PARTITION BY org_id, source, source_ref ORDER BY created_at, id) AS first_id
    FROM gtm_contacts
    WHERE source_ref <> ''
) d
WHERE c.id = d.id AND d.first_id <> c.id AND c.source_ref_duplicate_of IS NULL;
