-- forge:backward-compatible — additive index; the previous release never reads it.
-- Migration: connection_events_run_index
--
-- Everything one run did with its connections. Partial: most rows name no run.
CREATE INDEX CONCURRENTLY IF NOT EXISTS connection_events_run ON connection_events (run_id) WHERE run_id IS NOT NULL;
