-- forge:backward-compatible — additive index; previous releases never read it

-- Migration: trigger_events_admitted_index
--
-- A trigger's rate_limit (store.AdmitTriggerEvent): how many of one trigger's
-- firings launched or are about to since a moment. Partial, so it holds only
-- the pending and launched rows, and (trigger_id, created_at) makes the count
-- a short range scan however long the trigger's history grows.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_trigger_events_trigger_admitted
    ON trigger_events (trigger_id, created_at)
    WHERE outcome IN ('pending', 'launched') AND trigger_id IS NOT NULL;
