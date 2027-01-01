-- forge:backward-compatible — widens the chats visibility CHECK by one value, 'project'; every row the previous release wrote still satisfies it, and that release writes no 'project' row and reads one as private.
-- Migration: chat_visibility_project
-- Created: 2027-01-01T04:29:46Z
--
-- A chat's access gains a third value, 'project': "the same as its project".
-- The org reads such a chat while its project is shared with it, and only its
-- owner otherwise. NULL stays private and 'org' stays shared.
--
-- This release reads the value and writes it nowhere: every server must read it
-- correctly before anything stores it.
--
-- DROP and ADD are one ALTER TABLE: one lock, and no instant without the
-- constraint. The CHECK is added NOT VALID, so the ACCESS EXCLUSIVE lock is
-- held for the catalog change alone, not for a scan of the table; new and
-- updated rows are checked from this commit on. The next migration validates
-- the existing rows. lock_timeout bounds the wait behind a long transaction:
-- the migration fails after 5s and the next deploy retries it.
SET LOCAL lock_timeout = '5s';

ALTER TABLE chats
    DROP CONSTRAINT chats_visibility_valid,
    ADD CONSTRAINT chats_visibility_valid
        CHECK (visibility IS NULL OR (visibility IN ('org', 'project') AND org_id IS NOT NULL)) NOT VALID;
COMMENT ON COLUMN chats.visibility IS
    'Who besides the owner may read the chat: NULL private (the owner alone), ''org'' every live member of org_id, read-only, ''project'' the same as ''org'' while the chat''s project is shared with org_id and private otherwise. Set only by the owner; an org admin may clear it.';
