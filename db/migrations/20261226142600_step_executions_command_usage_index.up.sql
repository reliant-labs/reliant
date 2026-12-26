-- forge:backward-compatible — additive partial index; the previous release reads and writes step_executions exactly as before.

-- Migration: step_executions_command_usage_index
-- Created: 2026-12-26T07:57:32Z, re-versioned 2026-12-26T14:26:00Z
--
-- A run's page sums its attempts' command figures every few seconds while the
-- run is going (store.SumRunCommandUsage). A root run can hold tens of
-- thousands of attempts, nearly all without a command, and their rows are
-- wide: this reads only those with figures, from the index alone.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_step_executions_command_usage ON public.step_executions USING btree (workflow_id) INCLUDE (cpu_ms, peak_memory_bytes, written_bytes) WHERE (cpu_ms IS NOT NULL);
