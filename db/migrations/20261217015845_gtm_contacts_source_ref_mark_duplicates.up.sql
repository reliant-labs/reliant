-- forge:backward-compatible — sets the new source_ref_duplicate_of column on the later rows of a source key several contacts share; the previous release never names the column, and no row is merged, deleted or otherwise changed.

-- Migration: gtm_contacts_source_ref_mark_duplicates
-- Created: 2026-12-16T21:42:12Z
--
-- Unique prospect source keys, step 2 of 3 (step 1, 20261217015844, added
-- the column; step 3, 20261217015846, builds the unique index over the
-- unmarked rows). Every contact but the oldest of a shared (org_id, source,
-- source_ref), by created_at then id, gets the oldest one's id. Keys are
-- partitioned by org, so one org's contact never marks another's.
--
-- Run as a single top-level DO statement, NOT inside BEGIN/COMMIT: PostgreSQL
-- permits this block to commit each batch. Visit at most 500 contacts by primary
-- key per transaction, marking at most 500 rows, then release their locks before
-- advancing. No whole-table window scan or duplicate set is materialized.
-- The oldest lookup includes already marked rows, so a source key spanning
-- batches keeps the same winner. A retry starts at the beginning but never
-- updates an already marked row. The column-only expand step stays separate
-- from this backfill and the following concurrent unique-index step.
--
-- Post-deploy verification (prod): the duplicates found, per org:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "gtm contacts source_ref duplicates" \
--     "SELECT org_id, source, count(*) FROM gtm_contacts WHERE source_ref_duplicate_of IS NOT NULL GROUP BY 1, 2"
--
-- Rollback: none needed. The previous release never names the column.
DO $backfill$
DECLARE
    last_id TEXT;
    batch_ids TEXT[];
BEGIN
    LOOP
        SELECT array_agg(id ORDER BY id) INTO batch_ids
        FROM (
            SELECT id FROM gtm_contacts
            WHERE last_id IS NULL OR id > last_id
            ORDER BY id
            LIMIT 500
        ) batch;
        EXIT WHEN batch_ids IS NULL;

        SET LOCAL lock_timeout = '5s';
        UPDATE gtm_contacts c
        SET source_ref_duplicate_of = d.first_id
        FROM (
            SELECT candidate.id, oldest.id AS first_id
            FROM gtm_contacts candidate
            CROSS JOIN LATERAL (
                SELECT original.id FROM gtm_contacts original
                WHERE original.org_id = candidate.org_id
                  AND original.source = candidate.source
                  AND original.source_ref = candidate.source_ref
                ORDER BY original.created_at, original.id
                LIMIT 1
            ) oldest
            WHERE candidate.id = ANY(batch_ids)
              AND candidate.source_ref <> ''
              AND candidate.source_ref_duplicate_of IS NULL
        ) d
        WHERE c.id = d.id AND c.id <> d.first_id;

        last_id := batch_ids[array_length(batch_ids, 1)];
        COMMIT;
    END LOOP;
END
$backfill$;
