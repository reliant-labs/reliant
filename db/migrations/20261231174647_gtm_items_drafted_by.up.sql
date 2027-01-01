-- forge:backward-compatible — two new columns on gtm_items with a constant default (a catalog change, no rewrite); the previous release never names them, its inserts take the default, and its reads select named columns.

-- Migration: gtm_items_drafted_by
-- Created: 2026-12-31T17:46:47Z
--
-- What drafted an item, recorded when an agent creates it and never
-- rewritten: the chat it ran in, and the saved workflow that chat was
-- running. The workflow is kept beside the chat because a chat can switch
-- workflows later, and a workflow can be renamed. Both are '' for a person's
-- item and for every item saved before these columns, which nothing backfills;
-- created_workflow_id alone is '' for a chat that ran no saved workflow.
--
-- Neither has a foreign key: deleting a chat or a workflow must not touch the
-- item. An id whose row is gone reads as unknown.
--
-- lock_timeout bounds the wait for gtm_items' ACCESS EXCLUSIVE lock behind a
-- long transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the columns are there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm items drafted by" \
--     "SELECT count(*) FILTER (WHERE created_chat_id <> '') FROM gtm_items"
--
-- Rollback: none needed. The previous release never names the columns; they
-- stay in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items
    ADD COLUMN created_chat_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN created_workflow_id TEXT NOT NULL DEFAULT '';
