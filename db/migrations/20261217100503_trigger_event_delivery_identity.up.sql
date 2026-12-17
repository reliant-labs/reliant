-- forge:backward-compatible — nullable delivery identity preserves existing event writes and reads.
ALTER TABLE trigger_events ADD COLUMN delivery_key text;
