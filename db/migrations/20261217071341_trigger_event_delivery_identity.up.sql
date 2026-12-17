-- forge:backward-compatible — nullable delivery identity preserves existing event writes and reads.
ALTER TABLE trigger_events ADD COLUMN delivery_key text;
CREATE UNIQUE INDEX idx_trigger_events_delivery_key ON trigger_events (kind, delivery_key)
    WHERE delivery_key IS NOT NULL;
