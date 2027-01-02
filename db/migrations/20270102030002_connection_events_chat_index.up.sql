-- forge:backward-compatible — additive index; the previous release never reads it.
-- Migration: connection_events_chat_index
--
-- The rows that name one chat, cleared when that chat is deleted for good.
-- Partial: a row with no chat is never looked up by it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS connection_events_chat ON connection_events (chat_id) WHERE chat_id IS NOT NULL;
