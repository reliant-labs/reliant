-- forge:backward-compatible — additive index; previous releases never read it

-- Migration: chats_source_general_chat_index
--
-- chats.source_general_chat_id is ON DELETE SET NULL against chats, so every
-- chat deleted looks up the chats continued from it. With no index that is a
-- scan of the whole table PER CHAT deleted: 25 for one batch of a project's
-- delete (internal/store/project_delete.go), 4s at the median in prod
-- (2026-12-21, 181k chats) and growing with the table.
--
-- Partial: only a chat continued from a general chat has a value (none did in
-- prod on 2026-12-22), so the index is nearly empty and creating any other
-- chat writes nothing to it. The lookup is an equality, which implies the
-- predicate.
--
-- A build that fails leaves the index INVALID, and IF NOT EXISTS then skips
-- it: drop it with DROP INDEX CONCURRENTLY idx_chats_source_general_chat, then
-- run this statement again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chats_source_general_chat ON public.chats (source_general_chat_id)
    WHERE source_general_chat_id IS NOT NULL;
