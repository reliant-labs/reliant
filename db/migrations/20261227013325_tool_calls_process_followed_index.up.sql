-- forge:backward-compatible — additive partial index; the previous release reads and writes tool_calls exactly as before.

-- Migration: tool_calls_process_followed_index
--
-- The followed processes of calls that are over, for the reconciler's
-- background-process sweep (store.ListBackgroundedProcessToolCalls). The sweep
-- reads all of them, so the predicate does the work and any key would serve;
-- this one adds no further column to those whose change costs an index update.
-- A row leaves the index once its process has ended, so it holds few.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tool_calls_process_followed ON public.tool_calls USING btree (process_followed_since) WHERE (process_followed_since IS NOT NULL);
