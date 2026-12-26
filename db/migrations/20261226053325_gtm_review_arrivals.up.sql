-- forge:backward-compatible — a new table only; the previous release never reads or writes it.

-- Migration: gtm_review_arrivals
-- Created: 2026-12-26T05:33:25Z
--
-- When each item last started waiting on a reviewer ('' for none: it waits on
-- the org's owners and admins): it entered REVIEW, someone gave it to them
-- there, or its send was left in doubt. A person's newest arrival names their
-- Inbox item ("43 GTM items waiting for you"), so a row stays when the item
-- leaves the queue or goes to someone else: otherwise settling the newest
-- item, or a colleague taking it, would bring back an Inbox item they had
-- dismissed, and notify them of nothing new.
--
-- An item someone takes over themselves is no arrival either (taken_over): its
-- row says so, so that its age does not read as one. It dates their Inbox item
-- only when nothing else ever arrived.
--
-- One row per item and reviewer, not one per queue: items are saved in
-- serializable transactions, and a shared row would make parallel saves for
-- one reviewer fail each other.
--
-- Nothing is backfilled: an item in REVIEW with no row counts from its
-- created_at, and gets its row when it next changes.
--
-- The table is new and empty, so its index is built here.
--
-- Post-deploy verification (prod): the table exists:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm review arrivals" \
--     "SELECT count(*) FROM gtm_review_arrivals"
--
-- Rollback: none needed. The previous release never names the table; it
-- stays in place, unread.
SET LOCAL lock_timeout = '5s';

CREATE TABLE gtm_review_arrivals (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    item_id TEXT NOT NULL,
    reviewer_user_id TEXT NOT NULL DEFAULT '',
    arrived_at TIMESTAMPTZ NOT NULL,
    taken_over BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (org_id, item_id, reviewer_user_id),
    CONSTRAINT gtm_review_arrivals_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE
);
CREATE INDEX gtm_review_arrivals_org_id_reviewer_idx ON gtm_review_arrivals (org_id, reviewer_user_id, taken_over, arrived_at);
