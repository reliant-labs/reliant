-- forge:backward-compatible — a new table the previous release never reads, and deferred triggers that only write to it at commit, under an advisory lock of their own per project; what the previous release writes is marked, and stays unsent until a release with the sender runs.

-- Migration: app_audience_outbox
-- Created: 2027-01-02T13:33:21Z
--
-- The control plane keeps a copy of who can open the project each hosted app
-- belongs to (AppAccessInternalService.SetAppAudience) and decides access to
-- the app from it. This is reliant's outbox for those copies, one row per app,
-- keyed as its link is (project_hosted_apps): what is to be sent is never
-- stored, only that it must be. The worker (internal/appaudience) reads the
-- app's current state and the row's version in one statement and sends both.
--
-- version only ever rises: GREATEST(version + 1, the database clock in
-- microseconds). Not a plain counter: a row dropped and made again, or a
-- database restored from a backup, would start low, and the control plane,
-- which ignores a version that is not newer, would keep the old copy for good.
--
-- No foreign key: a row outlives its link, so that an app that lost its link
-- is still sent, closed.
--
-- The rows are written by the triggers below, in the transaction of the change,
-- so no writer of a project, its members or an app's link can be forgotten.
-- Every trigger is deferred to commit: the outbox rows are then locked after
-- every row the change itself locks, so a mark adds no lock order that a writer
-- could invert.
--
-- The triggers of one project take that project's advisory lock before they
-- mark, so two changes of it commit one after the other, and the second sees
-- the first: otherwise a person removed while an app is linked to the project
-- would not be seen by either, and the app could be sent with them still on it
-- and never marked again.
SET LOCAL lock_timeout = '5s';

CREATE TABLE app_audience_outbox (
    org_id          text NOT NULL,
    app_name        text NOT NULL,
    -- The last app id the link had. A link that loses its id (an app given to
    -- another project) does not clear it. NULL: none was ever known, and the
    -- row waits for one.
    hosted_app_id   text,
    version         bigint NOT NULL,
    -- The version the control plane last answered for; the row is due while it
    -- is behind version.
    sent_version    bigint NOT NULL DEFAULT 0,
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL DEFAULT NOW(),
    -- When the row became due and could be sent: what the age of an unsent
    -- change is measured from. A further change while it is due keeps it.
    due_since       timestamp with time zone NOT NULL DEFAULT NOW(),
    -- When the row was last marked: every row is marked again once a day.
    marked_at       timestamp with time zone NOT NULL DEFAULT NOW(),
    PRIMARY KEY (org_id, app_name)
);

CREATE INDEX app_audience_outbox_due ON app_audience_outbox (next_attempt_at)
    WHERE version > sent_version AND hosted_app_id IS NOT NULL;
CREATE INDEX app_audience_outbox_marked ON app_audience_outbox (marked_at);

COMMENT ON TABLE app_audience_outbox IS 'forge:no-entity';

-- app_audience_mark makes one app due.
CREATE FUNCTION app_audience_mark(p_org text, p_app text, p_app_id text) RETURNS void LANGUAGE sql AS $$
  INSERT INTO app_audience_outbox AS o (org_id, app_name, hosted_app_id, version)
  VALUES (p_org, p_app, NULLIF(p_app_id, ''), (extract(epoch FROM clock_timestamp()) * 1000000)::bigint)
  ON CONFLICT (org_id, app_name) DO UPDATE SET
    hosted_app_id   = COALESCE(EXCLUDED.hosted_app_id, o.hosted_app_id),
    version         = GREATEST(o.version + 1, EXCLUDED.version),
    attempts        = 0,
    next_attempt_at = EXCLUDED.next_attempt_at,
    due_since       = CASE WHEN o.version > o.sent_version AND o.hosted_app_id IS NOT NULL
                           THEN o.due_since ELSE EXCLUDED.due_since END,
    marked_at       = EXCLUDED.marked_at
$$;

-- app_audience_lock orders the marks of one project's changes until commit.
CREATE FUNCTION app_audience_lock(p_project text) RETURNS void LANGUAGE sql AS $$
  SELECT pg_advisory_xact_lock(hashtextextended('app-audience:' || p_project, 0))
$$;

-- app_audience_mark_project makes every app of a project due, in name order, so
-- that two changes never lock two rows in opposite orders. Each statement of a
-- plpgsql function reads afresh, so it sees a link committed while the change
-- waited for the lock.
CREATE FUNCTION app_audience_mark_project(p_project text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  l record;
BEGIN
  PERFORM app_audience_lock(p_project);
  FOR l IN SELECT org_id, app_name, hosted_app_id FROM project_hosted_apps
           WHERE project_id = p_project ORDER BY org_id, app_name LOOP
    PERFORM app_audience_mark(l.org_id, l.app_name, l.hosted_app_id);
  END LOOP;
END $$;

-- A project: who owns it, whether its org reads it, whether it is scheduled for
-- deletion, and its org. No column list on the trigger: a column list fires on
-- what a statement names, not on what changed. A project deleted outright is
-- reached through its links, which cascade.
CREATE FUNCTION app_audience_project_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM app_audience_mark_project(NEW.id);
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER app_audience_project_changed AFTER UPDATE ON projects
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW WHEN (OLD.visibility IS DISTINCT FROM NEW.visibility
    OR OLD.user_id IS DISTINCT FROM NEW.user_id
    OR OLD.delete_after IS DISTINCT FROM NEW.delete_after
    OR OLD.org_id IS DISTINCT FROM NEW.org_id)
  EXECUTE FUNCTION app_audience_project_changed();

-- The people named on a project.
CREATE FUNCTION app_audience_members_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    PERFORM app_audience_mark_project(OLD.project_id);
  END IF;
  IF TG_OP <> 'DELETE' THEN
    PERFORM app_audience_mark_project(NEW.project_id);
  END IF;
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER app_audience_members_changed AFTER INSERT OR UPDATE OR DELETE ON project_members
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW EXECUTE FUNCTION app_audience_members_changed();

-- An app's link: which project it names, the app id and who chose it. Not
-- updated_at, which every link request touches.
CREATE FUNCTION app_audience_link_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    -- Before the app's row: a stale link replaced by one to the same project
    -- holds that row while it takes the project's lock again.
    PERFORM app_audience_lock(OLD.project_id);
    PERFORM app_audience_mark(OLD.org_id, OLD.app_name, OLD.hosted_app_id);
    RETURN NULL;
  END IF;
  -- A link that newly names a project must be seen by a change of that
  -- project committing at the same time.
  IF TG_OP = 'INSERT' THEN
    PERFORM app_audience_lock(NEW.project_id);
  ELSIF OLD.project_id IS DISTINCT FROM NEW.project_id THEN
    PERFORM app_audience_lock(NEW.project_id);
  END IF;
  IF TG_OP = 'UPDATE' THEN
    IF (OLD.org_id, OLD.app_name) IS DISTINCT FROM (NEW.org_id, NEW.app_name) THEN
      PERFORM app_audience_mark(OLD.org_id, OLD.app_name, OLD.hosted_app_id);
      PERFORM app_audience_mark(NEW.org_id, NEW.app_name, NEW.hosted_app_id);
    ELSE
      PERFORM app_audience_mark(NEW.org_id, NEW.app_name, COALESCE(NEW.hosted_app_id, OLD.hosted_app_id));
    END IF;
  ELSE
    PERFORM app_audience_mark(NEW.org_id, NEW.app_name, NEW.hosted_app_id);
  END IF;
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER app_audience_link_added_or_removed AFTER INSERT OR DELETE ON project_hosted_apps
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW EXECUTE FUNCTION app_audience_link_changed();

CREATE CONSTRAINT TRIGGER app_audience_link_updated AFTER UPDATE ON project_hosted_apps
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW WHEN (OLD.project_id IS DISTINCT FROM NEW.project_id
    OR OLD.hosted_app_id IS DISTINCT FROM NEW.hosted_app_id
    OR OLD.linked_by IS DISTINCT FROM NEW.linked_by
    OR OLD.org_id IS DISTINCT FROM NEW.org_id
    OR OLD.app_name IS DISTINCT FROM NEW.app_name)
  EXECUTE FUNCTION app_audience_link_changed();

-- The first full send: every app that has a link. One row per link, and no link
-- is written between the trigger above and this (the trigger's lock).
SELECT app_audience_mark(org_id, app_name, hosted_app_id)
  FROM project_hosted_apps ORDER BY org_id, app_name;
