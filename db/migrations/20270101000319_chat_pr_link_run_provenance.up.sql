-- forge:backward-compatible — Adds nullable run provenance maintained for old and new link writers.
-- Migration: chat_pr_link_run_provenance
-- Created: 2027-01-01T00:03:19Z
--
-- The schema is the 473 migration(s) in this directory, applied in order (newest: 20261231223501_change_contributions.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Preserve the write that first supplies the workflow, including writes from
-- older servers during a rolling deploy. Later source/repository updates must
-- not move this event. Historical rows have no such provenance; updated_at is
-- the best available approximation for those that already name a workflow.
ALTER TABLE chat_pr_links ADD COLUMN run_linked_at timestamptz;
UPDATE chat_pr_links SET run_linked_at = updated_at WHERE run_id IS NOT NULL;

CREATE FUNCTION preserve_chat_pr_link_run_time() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        NEW.run_linked_at := OLD.run_linked_at;
    ELSE
        NEW.run_linked_at := NULL;
    END IF;
    IF NEW.run_id IS NOT NULL AND NEW.run_linked_at IS NULL THEN
        NEW.run_linked_at := NEW.updated_at;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER chat_pr_link_run_time
BEFORE INSERT OR UPDATE ON chat_pr_links
FOR EACH ROW EXECUTE FUNCTION preserve_chat_pr_link_run_time();

