-- forge:backward-compatible — a new table; the previous release neither reads nor writes it, and its deletes of attachments cascade into it.

-- Migration: attachment_delete_queue
-- Created: 2027-01-01T03:53:02Z
--
-- The attachments of chats that were deleted for good. Deleting a chat
-- removes the messages that name its attachments, and with them the only link
-- from the chat to those files, so the purge (internal/store/project_delete.go)
-- writes the ids down first. Nothing reads the table yet, and a row says only
-- that a deleted chat named the attachment: another chat may still use it.
--
--   - Ids only. The foreign key removes a row with its attachment, whichever
--     release or path deletes that (one file, or its owner's account).
--   - attachment_id is not unique: each deleted chat adds rows of its own,
--     so a reader that clears the rows it has seen, by id, cannot clear one
--     added meanwhile.
--   - ON UPDATE CASCADE: a row follows its attachment if the id changes.

-- The foreign key takes SHARE ROW EXCLUSIVE on attachments: lock_timeout
-- bounds how long writes to it can queue behind this migration.
SET LOCAL lock_timeout = '5s';

CREATE TABLE attachment_delete_queue (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    attachment_id text NOT NULL REFERENCES attachments (id) ON UPDATE CASCADE ON DELETE CASCADE,
    queued_at     timestamp with time zone NOT NULL DEFAULT now()
);
-- The cascade's lookup.
CREATE INDEX idx_attachment_delete_queue_attachment ON attachment_delete_queue (attachment_id);

-- Written only by the chat purge, in SQL of its own.
COMMENT ON TABLE attachment_delete_queue IS 'forge:no-entity';
