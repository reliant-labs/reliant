-- forge:backward-compatible — a new partial index; no release depends on it, and it holds only rows the previous release never writes.

-- Migration: messages_author_user_index
--
-- The messages a chat member wrote (author_user_id set; control-plane
-- docs/design/chat-collaboration.md §5.3, §6.1), newest first per chat, by
-- created_at: a member's message counts as a turn from when it was delivered
-- into the transcript, which is when the calls that answer it start. The
-- member's branch of store.LatestHumanTurnAuthor, which every LLM call of a
-- chat in an org runs: one index probe. The owner's branch, by send time, is
-- idx_messages_chat_owner_turn. Model output, tool results, agent and
-- workflow messages, the owner's own and every row written before
-- collaboration carry no author_user_id, and are not in it.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_messages_chat_author
    ON public.messages (chat_id, created_at DESC)
    WHERE author_user_id IS NOT NULL;
