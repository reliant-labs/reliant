-- forge:backward-compatible — one new nullable column on gtm_items with no default (a catalog change) and a NOT VALID foreign key on it (validated in 20261210171639_gtm_items_event_id_validate); the previous release never names it, its inserts leave it NULL, and its reads select named columns.

-- Migration: gtm_items_event_id
-- Created: 2026-12-10T17:16:32Z
--
-- The event an item was drafted for (research/gtm/phase4/design-events.md,
-- §4): a CFP proposal, a "see you there" post, a follow-up to someone met
-- there. NULL for none. Deleting the event unlinks the item (SET NULL names
-- event_id alone, so org_id, in the same key, is never nulled); the item
-- stays. event_id is not content: linking an approved item to an event
-- never drops it back to REVIEW, as campaign_id does not.
--
-- The foreign key is added NOT VALID, so gtm_items' ACCESS EXCLUSIVE lock is
-- held for the catalog change only, never for a scan;
-- 20261210171636_gtm_items_event_id_index builds the index concurrently and
-- 20261210171639_gtm_items_event_id_validate validates the existing rows
-- (all NULL, which the key admits) in its own transaction. lock_timeout
-- bounds the wait behind a long transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the column is there and unused yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items event_id" \
--     "SELECT count(*) FILTER (WHERE event_id IS NOT NULL) FROM gtm_items"
--
-- Rollback: none needed. The previous release never names the column; it
-- stays in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items ADD COLUMN event_id TEXT;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_event_same_org_fkey
    FOREIGN KEY (org_id, event_id) REFERENCES gtm_events (org_id, id)
    ON DELETE SET NULL (event_id) NOT VALID;
-- The index on event_id is built concurrently in its own migration,
-- 20261210171636_gtm_items_event_id_index.
