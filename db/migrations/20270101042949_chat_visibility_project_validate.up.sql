-- forge:backward-compatible — validates existing rows against the widened chats visibility CHECK; every row already satisfied the narrower CHECK it replaced, and nothing is written.
-- Migration: chat_visibility_project_validate
-- Created: 2027-01-01T04:29:49Z
--
-- The previous migration added the widened CHECK NOT VALID. Validate it here,
-- in its own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE,
-- which blocks neither reads nor writes of chats while it scans. lock_timeout
-- bounds the wait.
SET LOCAL lock_timeout = '5s';

ALTER TABLE chats VALIDATE CONSTRAINT chats_visibility_valid;
