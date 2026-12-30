-- forge:backward-compatible — drops a foreign key; the previous release never names it and reads and writes the column as before.

-- Migration: chats_end_user_no_fk
-- Created: 2026-12-29T22:53:42Z
--
-- A chat keeps its end user's id when that end user is deleted
-- (EngineEndUserService.DeleteEndUser): what its runs may do is decided by this
-- column, so it is written when the chat is created and never cleared. The id
-- is minted by the server and never used again.
--
-- It comes after 20261230092301_workflows_end_user_no_fk, never before it: see
-- there.
--
-- With no key, a new chat for an end user holds that end user's row
-- (FOR KEY SHARE, internal/launch) in the transaction that creates it, and is
-- refused when the row is gone.
--
-- DROP CONSTRAINT takes ACCESS EXCLUSIVE on chats and engine_end_users for a
-- catalog change only: no scan and no rewrite. New queries on those tables
-- queue behind it while it waits, so lock_timeout bounds each wait at 5s. The
-- migrator tries five times; if every try times out nothing is applied, the
-- schema stays at the previous version and the process applying it exits, so
-- its restart tries again.
SET LOCAL lock_timeout = '5s';

ALTER TABLE chats
    DROP CONSTRAINT chats_end_user_id_fkey;
COMMENT ON COLUMN chats.end_user_id IS
    'The Engine end user (engine_end_users.id) the chat was started for; NULL for every other chat. Kept when the end user is deleted; no foreign key, on purpose. An end-user session token reaches only its own end user''s chats.';
