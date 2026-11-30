-- forge:backward-compatible — additive partial index; the previous release reads and writes step_executions exactly as before.

-- Migration: step_executions_run_index
--
-- WorkflowStatus judges a completed run's outcome from the node attempts
-- recorded under its run id (store.FirstHandledNodeFailure), and nothing
-- indexed run_id: the read walked every attempt the run's reused root
-- workflow id ever recorded, then filtered on run_id. Prod, 2026-11-29: a
-- chat's root workflow held 56k attempts (432 workflows under it), the read
-- ran 8-30s, and at 30s it took the WorkflowStatus attempt's whole deadline
-- with it: "record completed status of workflow …: orm: transaction begin
-- failed: context deadline exceeded", retried up to three times.
--
-- Keyed by run_id then workflow_id, so the read starts from one run's own
-- attempts. Partial: attempts recorded before the column existed carry NULL
-- and are never read by run id.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_step_executions_run ON public.step_executions USING btree (run_id, workflow_id) WHERE (run_id IS NOT NULL);
