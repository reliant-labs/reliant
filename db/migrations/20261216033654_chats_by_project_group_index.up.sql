-- forge:backward-compatible — a new partial index; no statement of the previous release changes meaning, and the index covers only rows (project_group_id set) that release lists the same way it always did.

-- Migration: chats_by_project_group_index
-- Created: 2026-12-16T03:36:54Z
--
-- A project group's chat list (ListChats with project_group_id): a person's
-- chats started on one group, most recently active first, then narrowed to
-- one org. The index 20261130092001_chat_project_group left for "a later
-- chats of this group filter". Group chats are a slice of chats, so a
-- partial index keeps it small and keeps every one-project chat write from
-- paying for it. org_id is not a key column, for chats_by_app's reason: the
-- org filter also admits a person's chats with no org (core.OrgScope), an OR
-- the index could not seek on, and one person's chats of one group are few.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file. IF NOT EXISTS makes a retry after a failed build a
-- no-op only when the index is valid; an INVALID leftover is dropped by hand
-- (DROP INDEX CONCURRENTLY chats_by_project_group) before the retry.
CREATE INDEX CONCURRENTLY IF NOT EXISTS chats_by_project_group ON public.chats (user_id, project_group_id, last_active DESC) WHERE project_group_id IS NOT NULL;
