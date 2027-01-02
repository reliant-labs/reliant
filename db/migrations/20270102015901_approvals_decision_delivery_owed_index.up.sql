-- forge:backward-compatible — a new partial index over a column the previous release never writes, so it is empty for every row it inserts.

-- Migration: approvals_decision_delivery_owed_index
--
-- The reconciler's read of the decisions still to be sent, oldest due first.
-- All but none of the rows owe nothing, so the index holds only the debts.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS approvals_decision_delivery_owed ON public.approvals (decision_delivery_due_at) WHERE decision_delivery_due_at IS NOT NULL;
