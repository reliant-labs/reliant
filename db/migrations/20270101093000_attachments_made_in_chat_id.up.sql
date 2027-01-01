-- forge:backward-compatible — adds a nullable column with no default; the previous release never names it and its inserts leave it NULL

-- Migration: attachments_made_in_chat_id
-- Created: 2027-01-01T09:30:00Z
--
-- The chat whose run made a file (chatattach.Stamp). A chat started from an
-- end user's run takes a file by id only when it made the file or its history
-- holds it (store.GetAttachmentsForChat).
--
-- No foreign key, backfill or index: the column is read with the row, by id.
-- NULL is an upload, a file reference, or a row written before this column.
--
-- Adding a nullable column with no default changes only the catalog: the
-- ACCESS EXCLUSIVE lock rewrites and scans nothing. lock_timeout bounds the
-- wait behind a long transaction.
SET LOCAL lock_timeout = '5s';

ALTER TABLE attachments
    ADD COLUMN made_in_chat_id text;
COMMENT ON COLUMN attachments.made_in_chat_id IS
    'The chat whose run made the file; NULL: none recorded. It records where a file was made and must never decide whether a file is deleted.';
