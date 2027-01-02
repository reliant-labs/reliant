-- forge:backward-compatible — additive partial index; the previous release reads and writes tool_calls exactly as before.

-- Migration: tool_calls_thread_spawn_index
--
-- The spawn calls of one thread, oldest first, for store.ListSpawnChildren,
-- which a turn reads before its model call. idx_tool_calls_thread_id finds
-- every call of the thread, and a long thread has thousands for a few spawns.
-- Only spawn calls are in this index, so a write of any other call adds nothing
-- to it.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file. It reads the whole table once. IF NOT EXISTS makes a
-- retry after a failed build a no-op only when the index is valid; an INVALID
-- leftover is dropped by hand
-- (DROP INDEX CONCURRENTLY idx_tool_calls_thread_spawn) before the retry.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tool_calls_thread_spawn ON public.tool_calls USING btree (thread_id, requested_at) WHERE (tool_name = 'spawn');
