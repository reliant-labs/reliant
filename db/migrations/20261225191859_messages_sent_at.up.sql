-- forge:backward-compatible — a nullable column with no default (a catalog-only change) that the previous release never reads or writes; nothing is backfilled.

-- Migration: messages_sent_at
--
-- When the person who wrote a human message sent it. messages.created_at is
-- when the row was written, which orders the transcript: for a message sent
-- straight into the chat that is the send, but a message sent into a running
-- thread is queued in agent_messages and written only when the thread drains
-- its mailbox, possibly much later. Whose turn came last in a chat is decided
-- by when the owner sent, never by when their message was delivered
-- (store.LatestHumanTurnAuthor; control-plane
-- docs/design/chat-collaboration.md §5.3 rule 2), so the send time is kept.
--
-- Set exactly when the row carries a human author stamp (author_user_id or
-- author_name): by the send path for a message it saves, and by the drain
-- from agent_messages.created_at, the time the message was queued. NULL for
-- every other row, for every row written before this column, and for a row an
-- older worker drains during a rollout. A NULL never stands in for a send
-- time: an owner's row without one does not end a chat member's span.
ALTER TABLE messages
    ADD COLUMN sent_at timestamptz;

COMMENT ON COLUMN messages.sent_at IS
    'When the human who wrote this message sent it (the queue time for a queued message, which created_at, the delivery, can be much later); set only on rows stamped with an author, NULL otherwise and on older rows.';
