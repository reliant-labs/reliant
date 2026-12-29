-- forge:backward-compatible — drops a foreign key; the previous release never names it and reads and writes the column as before.

-- Migration: workflows_end_user_no_fk
-- Created: 2026-12-29T22:53:41Z
--
-- A run keeps its end user's id when that end user is deleted, and with it the
-- limits of an end user's run. The id is minted by the server and never used
-- again, so after a deletion it names nobody.
--
-- This key goes before the one on chats
-- (20261229225342_chats_end_user_no_fk): a run copies its chat's end user on
-- insert, so a key left here would refuse new runs in a chat that keeps the id
-- of a deleted end user.
--
-- DROP CONSTRAINT takes ACCESS EXCLUSIVE on workflows and engine_end_users for
-- a catalog change only: no scan and no rewrite. lock_timeout bounds the wait
-- behind a long transaction: the migration then fails with nothing applied and
-- the next deploy retries it.
SET LOCAL lock_timeout = '5s';

ALTER TABLE workflows
    DROP CONSTRAINT workflows_end_user_id_fkey;
COMMENT ON COLUMN workflows.end_user_id IS
    'The Engine end user (engine_end_users.id) the run was started for: its chat''s, filled on insert (workflows_inherit_chat_org). NULL for every other run. Kept when the end user is deleted; no foreign key, on purpose. Authorization reads the run''s chat; this is attribution.';
