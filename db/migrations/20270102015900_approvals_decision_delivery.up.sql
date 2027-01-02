-- forge:backward-compatible — one nullable column with no default (a catalog-only change) that the previous release never reads or writes; every existing row owes nothing, which is NULL.

-- Migration: approvals_decision_delivery
--
-- A decision is saved before the run that waits for it is told. The request
-- that saved it tells the run at once; this column says that it has yet to,
-- so that the reconciler can when the request failed or its process died
-- (internal/handlers/approval/decision_delivery.go). Questions have the same
-- (answer_delivery_due_at).
--
-- Decisions saved before this column owe nothing and are never sent: their
-- runs went on long ago.
ALTER TABLE approvals
    ADD COLUMN decision_delivery_due_at timestamptz;

COMMENT ON COLUMN approvals.decision_delivery_due_at IS
    'Set while this approval''s saved decision is still to be sent to the run that waits for it: the earliest time the reconciler may try. NULL when nothing is owed.';
