-- forge:backward-compatible — nullable delivery identity preserves existing event writes and reads.
-- Build separately from ADD COLUMN so its exclusive lock is released before the scan.
CREATE UNIQUE INDEX CONCURRENTLY idx_trigger_events_delivery_key ON trigger_events (kind, delivery_key)
    WHERE delivery_key IS NOT NULL;
