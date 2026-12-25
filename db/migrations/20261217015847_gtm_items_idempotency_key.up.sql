-- forge:backward-compatible — one new text column on gtm_items with a constant default (a catalog change) and a NOT VALID CHECK; the previous release never names it and its inserts take the default.

-- Migration: gtm_items_idempotency_key
-- Created: 2026-12-16T21:42:19Z
--
-- An item's idempotency key (research/gtm/phase5/design-workflow-state.md
-- §3.2): a workflow that saves an item and then does a second step with it
-- (links it to an event, opens a pull request for it) names the save with a
-- key of its own making, such as "event-follow-up:<event>:<contact>". A save
-- with a key the org already holds creates nothing and returns that item, so
-- a run retried between the two steps finds the item it saved instead of
-- saving another. '' is no key. 20261217015848 makes a key unique per org.
--
-- The CHECK is added NOT VALID, so gtm_items' ACCESS EXCLUSIVE lock is held
-- for catalog changes only; every existing row holds the default, which it
-- admits. It binds every new and updated row now; a later migration may
-- validate it.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_items idempotency_key" \
--     "SELECT count(*) FILTER (WHERE idempotency_key <> '') FROM gtm_items"
--
-- Rollback: none needed. The previous release never names the column.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_idempotency_key_len
    CHECK (length(idempotency_key) <= 200) NOT VALID;
