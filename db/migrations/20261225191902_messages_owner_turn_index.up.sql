-- forge:backward-compatible — a new partial index; no release depends on it, and it holds only rows the previous release never writes.

-- Migration: messages_owner_turn_index
--
-- The owner's own stamped messages in an org's chat (author_name set,
-- author_user_id NULL) that carry a send time, newest send first per chat:
-- the owner's branch of store.LatestHumanTurnAuthor, which every LLM call of
-- a chat in an org runs (control-plane docs/design/chat-collaboration.md
-- §5.3). One index probe. A chat member's branch is idx_messages_chat_author.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_messages_chat_owner_turn
    ON public.messages (chat_id, sent_at DESC)
    WHERE author_user_id IS NULL AND author_name IS NOT NULL AND sent_at IS NOT NULL;
