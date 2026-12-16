-- forge:backward-compatible — one new nullable column on gtm_contacts, set only on the later rows of a source key several contacts share; the previous release never names it, and no row is merged, deleted or otherwise changed.

-- Migration: gtm_contacts_source_ref_duplicates
-- Created: 2026-12-16T02:33:01Z
--
-- Unique prospect source keys, step 1 of 2
-- (research/gtm/phase5/design-workflow-state.md §3.2). A contact's
-- (source, source_ref) is its id at the source: an Apollo person id, the URL
-- of a fundraising opportunity, a web prospect's key. The index on it was
-- not unique (20261201200500_gtm_prospects), so a model that missed a
-- lookup could record the same person twice. 20261216023305 makes it
-- unique.
--
-- An org may already hold such duplicates, and they are a person's to merge:
-- this migration never merges or deletes a contact. It marks every contact
-- but the oldest of a shared key (by created_at, then id) with
-- source_ref_duplicate_of, the id of that oldest contact, and the unique
-- index leaves the marked rows out. The prospect page shows the mark; the
-- service never sets it on a new row, and the column has no foreign key
-- (deleting the oldest contact must not pull its duplicates into the index
-- together). source_ref, revision and updated_at are left as they are.
--
-- Post-deploy verification (prod): the duplicates found, per org:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "gtm contacts source_ref duplicates" \
--     "SELECT org_id, source, count(*) FROM gtm_contacts WHERE source_ref_duplicate_of IS NOT NULL GROUP BY 1, 2"
--
-- Rollback: none needed. The previous release never names the column.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_contacts ADD COLUMN source_ref_duplicate_of TEXT;
UPDATE gtm_contacts c
SET source_ref_duplicate_of = d.first_id
FROM (
    SELECT id, first_value(id) OVER (PARTITION BY org_id, source, source_ref ORDER BY created_at, id) AS first_id
    FROM gtm_contacts
    WHERE source_ref <> ''
) d
WHERE c.id = d.id AND d.first_id <> c.id;
