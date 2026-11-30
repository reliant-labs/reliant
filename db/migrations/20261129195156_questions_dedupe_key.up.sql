-- forge:backward-compatible — additive nullable columns and one with a default; the previous release reads questions by named columns and inserts without these, so every row it writes is an unkeyed question whose answer is delivered, as before.

-- Migration: questions_dedupe_key
-- Created: 2026-11-29T19:51:56Z
--
-- An ask_question node with async: true posts its question to the run
-- owner's Inbox without waiting, and may name it with a key so that a later
-- run (another chat) reads, re-asks or withdraws the same question.
--
--   owner_id            the run owner (the chat's user) a keyed question is
--                       scoped to; the key is unique per owner, across chats.
--   dedupe_key          the node's key; NULL for every other question.
--   record_answer_only  the answer is recorded on the row and delivered to no
--                       thread: the node reads it by key. An ask_user async
--                       question (false) has its answer sent to the thread
--                       that asked, as before.
--
-- The unique index on (owner_id, dedupe_key) is the next migration: it is
-- built CONCURRENTLY, which must be alone in its file.
ALTER TABLE questions
    ADD COLUMN owner_id text,
    ADD COLUMN dedupe_key text,
    ADD COLUMN record_answer_only boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN questions.owner_id IS
    'The run owner a keyed async ask_question is scoped to; NULL on other questions.';
COMMENT ON COLUMN questions.dedupe_key IS
    'An async ask_question node''s key, unique per owner_id; NULL on other questions.';
COMMENT ON COLUMN questions.record_answer_only IS
    'True for an async ask_question node''s question: its answer is recorded here and messaged to no thread.';
