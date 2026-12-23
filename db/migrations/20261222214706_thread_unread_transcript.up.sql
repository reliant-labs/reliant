-- forge:backward-compatible — a nullable column with no default; the previous release neither reads nor writes it.

-- Migration: thread_unread_transcript
-- Created: 2026-12-22T21:47:06Z
--
-- unread_transcript_seq is the chat seq of the oldest voice-call line
-- (messages.display_style TRANSCRIPT) in the thread that its agent has not
-- been given; NULL when there is none. Writing such a line sets it, and the
-- next message that starts or continues the agent's run takes it and hands
-- the lines over (internal/spokencontext), in one transaction each, so a line
-- is given once.
ALTER TABLE threads ADD COLUMN unread_transcript_seq bigint;
