-- forge:backward-compatible — a new table the previous release never reads or writes; its trigger on projects only deletes from that table.

-- Migration: project_members
-- Created: 2027-01-01T22:50:23Z
--
-- The people a project's owner named to read it (control-plane
-- docs/design/per-person-sharing.md §2.1): one row per person. There is no
-- level: a row lets its person read the project, its team memory and the chats
-- that follow it, and nothing else. The owner is never a row: ownership is
-- projects.user_id.
--
-- A row admits its holder only while they are a live member of the project's
-- org, asked at every decision (internal/authz), so a removed member's row
-- grants nothing. Only internal/store reads or writes it, and only
-- internal/authz decides from it.
--
-- projects.visibility gets no value for it: a project shared with named people
-- stays NULL, which an older server reads as private.
SET LOCAL lock_timeout = '5s';

CREATE TABLE project_members (
    project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    text NOT NULL CHECK (user_id <> ''),
    granted_by text NOT NULL CHECK (granted_by <> ''),
    created_at timestamp with time zone NOT NULL DEFAULT NOW(),
    PRIMARY KEY (project_id, user_id)
);
COMMENT ON TABLE project_members IS
    'People who may read a project (view only); the owner is projects.user_id, never a row. Decided on only in internal/authz.';

-- The projects a person holds a grant on, newest first (the shared lists), and
-- the account purge.
CREATE INDEX project_members_user ON project_members (user_id, created_at DESC);

-- At most 25 people per project (core.MaxProjectMembers), held by the database
-- so no writer can race past it: the project's row lock orders two inserts, and
-- the count after it sees the first.
CREATE FUNCTION project_members_cap() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM 1 FROM projects WHERE id = NEW.project_id FOR NO KEY UPDATE;
  IF (SELECT count(*) FROM project_members
      WHERE project_id = NEW.project_id AND user_id <> NEW.user_id) >= 25 THEN
    RAISE EXCEPTION 'a project has at most 25 members'
      USING ERRCODE = 'check_violation', CONSTRAINT = 'project_members_at_most_25';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER project_members_cap BEFORE INSERT ON project_members
  FOR EACH ROW EXECUTE FUNCTION project_members_cap();

-- A grant names people of the org it was made in, so a project that changes
-- org keeps none, whichever release moves it. store.MoveProjectOrg removes and
-- records them before it restamps the project; this holds every other writer
-- of projects.org_id to the same.
CREATE FUNCTION project_members_clear_on_org_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM project_members WHERE project_id = NEW.id;
  RETURN NULL;
END $$;

CREATE TRIGGER project_members_org_change AFTER UPDATE OF org_id ON projects
  FOR EACH ROW WHEN (OLD.org_id IS DISTINCT FROM NEW.org_id)
  EXECUTE FUNCTION project_members_clear_on_org_change();
