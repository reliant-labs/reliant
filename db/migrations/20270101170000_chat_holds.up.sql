-- forge:backward-compatible — adds a new table the previous release never reads or writes.

-- Migration: chat_holds
--
-- A chat can be held for a reason, and then none of its runs starts or goes
-- on. One row per chat and reason, so that several reasons can hold a chat at
-- once and each ends by itself. A chat is held while it has any row, whatever
-- the reason says: one this release does not know holds it too.
--
-- A reason that stops applying sets ended_at and keeps its row, so nothing
-- starts by itself at that moment. Once every reason has ended, the chat's
-- owner continues the chat, which deletes the rows.
--
-- The primary key serves the one read there is: a chat's rows, each time a run
-- of it is about to start or go on.
--
-- Rollback: none needed. The previous release never names the table, and
-- starts runs as if it were empty.
CREATE TABLE chat_holds (
    chat_id       text NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    reason        text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    -- When the reason stopped applying; NULL while it lasts.
    ended_at      timestamptz,
    -- When the chat's run was sent its pause; NULL until then.
    pause_sent_at timestamptz,
    PRIMARY KEY (chat_id, reason)
);
