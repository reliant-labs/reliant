-- forge:backward-compatible — additive index; previous releases never read it

-- Migration: chats_phone_index
--
-- The Phone page lists a person's phone chats, most recently active first
-- (store.ListChats with core.ChatKindPhone). They are a few among all of a
-- person's chats (184k for the largest account in prod, 2026-12-23), so without
-- this the list walks idx_chats_user_live_last_active past everything else.
--
-- A build that fails leaves the index INVALID, and IF NOT EXISTS then skips
-- it: drop it with DROP INDEX CONCURRENTLY idx_chats_user_phone, then run this
-- statement again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chats_user_phone ON public.chats (user_id, last_active DESC, id DESC)
    WHERE phone_chat;
