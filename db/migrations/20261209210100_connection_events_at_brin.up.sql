-- forge:backward-compatible — additive index; the previous release never reads it.
-- Migration: connection_events_at_brin
--
-- The retention job deletes the oldest rows by time. Rows are appended in time
-- order, so a BRIN index on at finds the old ones without scanning the table,
-- and costs almost nothing to maintain on the audit write path.
CREATE INDEX CONCURRENTLY IF NOT EXISTS connection_events_at_brin ON connection_events USING brin (at);
