-- forge:backward-compatible — additive partial index; the previous release reads and writes tool_calls exactly as before.

-- Migration: tool_calls_command_usage_index
-- Created: 2026-12-26T07:57:33Z, re-versioned 2026-12-26T09:50:08Z
--
-- The background commands of a run, for the same sum as
-- idx_step_executions_command_usage (store.SumRunCommandUsage). Only a closed
-- background command has figures here, so the index holds few rows.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tool_calls_command_usage ON public.tool_calls USING btree (thread_id, requested_at) INCLUDE (chat_id, cpu_ms, peak_memory_bytes, written_bytes) WHERE (cpu_ms IS NOT NULL);
