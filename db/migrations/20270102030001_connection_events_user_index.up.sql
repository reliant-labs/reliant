-- forge:backward-compatible — additive index; the previous release never reads it.
-- Migration: connection_events_user_index
--
-- One person's rows, whatever the connection: what removing them after an
-- account deletion looks up, batch by batch.
CREATE INDEX CONCURRENTLY IF NOT EXISTS connection_events_user ON connection_events (user_id);
