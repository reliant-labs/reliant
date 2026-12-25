-- forge:backward-compatible — adds a new table the previous release never reads or writes.

-- Migration: chat_inbox_notes
--
-- What a chat put in its owner's Inbox when its activity was last announced,
-- as a hash ('' is nothing). An activity announcement compares it with what
-- the chat has there now, and tells the owner's clients to read their Inbox
-- again only when the two differ (internal/chatactivity).
--
-- It is state, so it has a row of its own rather than living in user_updates,
-- the log of what was announced: finding a chat's newest event there needs an
-- index entry per event (about 20,000 a day in prod, 2026-12-24), while a note
-- is written once per chat and again only when it changes. Nor is it a column
-- of chats: the announcement holds its user's sequence lock, which writers
-- that have locked the chat row go on to wait for, so locking that row here
-- could deadlock with them. Announcements write this table under that lock; the
-- only other writer is a chat's creation, which adds its row with an empty
-- note before anyone else can see the chat. A note found unusable is dropped.
--
-- A missing row is a chat from before this table. What it last announced is
-- unknown, so its next announcement tells the clients to read.
--
-- Rollback: none needed. The previous release never names the table. Notes
-- left behind go stale; the first announcement after a later release may then
-- miss a change that release did not see, which a client's next read repairs.
CREATE TABLE chat_inbox_notes (
    chat_id    text NOT NULL PRIMARY KEY REFERENCES chats(id) ON DELETE CASCADE,
    note       text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
