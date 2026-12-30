-- forge:backward-compatible — adds a nullable column with no default; the previous release never names it and its inserts leave it NULL

-- Migration: attachments_end_user_id
-- Created: 2026-12-29T19:19:03Z
--
-- An attachment belongs to the end user its run acts for (chats.end_user_id,
-- a Reliant Engine end user). Every run that stores a file records it
-- (chatattach.Stamp), and a chat takes a file by id only when the two name
-- the same end user, or neither names one (authz.OwnAttachment).
--
-- No foreign key, on purpose: the mark outlives the end user. Deleting an end
-- user clears chats.end_user_id (ON DELETE SET NULL) and leaves this column,
-- so their files stay marked as theirs and never become files of none.
-- engine_end_users ids are minted by the server and never used again, so a
-- mark left behind matches nothing.
--
-- NULL is a file made for no end user: an upload, a run of a chat without
-- one, and every row written before this column. Nothing is backfilled.
--
-- Adding a nullable column with no default changes only the catalog: the
-- ACCESS EXCLUSIVE lock rewrites and scans nothing. lock_timeout bounds the
-- wait behind a long transaction.
SET LOCAL lock_timeout = '5s';

ALTER TABLE attachments
    ADD COLUMN end_user_id text;
COMMENT ON COLUMN attachments.end_user_id IS
    'The Engine end user (engine_end_users.id) the run that made the file acted for; NULL: none. No foreign key on purpose: the mark outlives the end user, so a deleted end user''s files never become files of none.';
