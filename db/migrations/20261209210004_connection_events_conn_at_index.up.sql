-- forge:backward-compatible — additive index; the previous release never reads it.
-- Migration: connection_events_conn_at_index
--
-- A connection's activity over time (the since filter, newest first).
CREATE INDEX CONCURRENTLY IF NOT EXISTS connection_events_conn_at ON connection_events (connection_id, at DESC);
