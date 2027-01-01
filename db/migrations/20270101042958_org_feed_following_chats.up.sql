-- forge:backward-compatible — replaces the org feed's functions and triggers, which only append to org_updates; for every row the previous release writes (no chat is 'project') they append what they appended before.
-- Migration: org_feed_following_chats
-- Created: 2027-01-01T04:29:58Z
--
-- The org feed (20261112195259_org_feed_triggers) with chats that follow their
-- project. A chat is shared when its visibility is 'org', or 'project' while
-- its project is shared with the chat's org (org_feed_chat_shared). That
-- depends on two rows, so each one's trigger reports what its own change did:
--
--   chats: a change of visibility, project or org, judged against the project
--     as it is now. 'org' to 'project' and back while the project is shared
--     changes nothing and appends nothing.
--   projects: a change of visibility or org, and a delete, appends the same
--     row for each chat of the project that follows it.
--
-- A decision that reads the other row takes the org's feed lock first
-- (org_feed_lock) and reads after, as org_feed_chat_activity does, so a row
-- about a chat can never follow the one that made it private.
--
-- A chat born shared is reported by a constraint trigger deferred to commit:
-- the org counter stays the transaction's last lock, whatever else the
-- transaction that creates the chat writes.
SET LOCAL lock_timeout = '5s';

CREATE FUNCTION org_feed_chat_shared(p_visibility text, p_project text, p_org text)
RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT CASE p_visibility
    WHEN 'org' THEN true
    WHEN 'project' THEN EXISTS (
      SELECT 1 FROM projects p WHERE p.id = p_project AND p.org_id = p_org AND p.visibility = 'org')
    ELSE false
  END
$$;

-- The org counter's row lock, which every append holds until it commits. No
-- row means nothing was ever appended for the org, so there is nothing to
-- order against.
CREATE FUNCTION org_feed_lock(p_org text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  PERFORM 1 FROM update_stream_counters WHERE stream_kind = 'org' AND stream_id = p_org FOR UPDATE;
END $$;

-- OrgUpdateType: 1 SHARED, 2 UNSHARED, 3 CHANGED, 4 DELETED.
CREATE OR REPLACE FUNCTION org_feed_chats() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  was boolean;
  shared boolean;
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.visibility = 'project' THEN
      PERFORM org_feed_lock(OLD.org_id);
    END IF;
    IF org_feed_chat_shared(OLD.visibility, OLD.project_id, OLD.org_id) THEN
      PERFORM org_feed_append(OLD.org_id, 4, 'chat', OLD.id, OLD.user_id, OLD.project_id, NULL, NULL);
    END IF;
    RETURN OLD;
  END IF;

  IF OLD.visibility IS NOT DISTINCT FROM NEW.visibility AND OLD.project_id IS NOT DISTINCT FROM NEW.project_id
     AND OLD.org_id IS NOT DISTINCT FROM NEW.org_id AND OLD.title IS NOT DISTINCT FROM NEW.title
     AND OLD.state IS NOT DISTINCT FROM NEW.state THEN
    RETURN NEW;
  END IF;
  IF OLD.visibility = 'project' THEN
    PERFORM org_feed_lock(OLD.org_id);
  END IF;
  IF NEW.visibility = 'project' THEN
    PERFORM org_feed_lock(NEW.org_id);
  END IF;
  was := org_feed_chat_shared(OLD.visibility, OLD.project_id, OLD.org_id);
  shared := org_feed_chat_shared(NEW.visibility, NEW.project_id, NEW.org_id);
  IF was AND shared AND OLD.org_id IS NOT DISTINCT FROM NEW.org_id THEN
    IF OLD.title IS DISTINCT FROM NEW.title OR OLD.state IS DISTINCT FROM NEW.state THEN
      PERFORM org_feed_append(NEW.org_id, 3, 'chat', NEW.id, NEW.user_id, NEW.project_id, NEW.title, NULL);
    END IF;
    RETURN NEW;
  END IF;
  IF was THEN
    PERFORM org_feed_append(OLD.org_id, 2, 'chat', OLD.id, OLD.user_id, OLD.project_id, NULL, NULL);
  END IF;
  IF shared THEN
    PERFORM org_feed_append(NEW.org_id, 1, 'chat', NEW.id, NEW.user_id, NEW.project_id, NEW.title, NULL);
  END IF;
  RETURN NEW;
END $$;

-- A chat born shared: SHARED, judged at commit from the row as it is then.
CREATE FUNCTION org_feed_chats_born() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  c record;
BEGIN
  PERFORM org_feed_lock(NEW.org_id);
  SELECT id, org_id, user_id, project_id, title, visibility INTO c FROM chats WHERE id = NEW.id;
  IF FOUND AND org_feed_chat_shared(c.visibility, c.project_id, c.org_id) THEN
    PERFORM org_feed_append(c.org_id, 1, 'chat', c.id, c.user_id, c.project_id, c.title, NULL);
  END IF;
  RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION org_feed_projects() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  c record;
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.visibility = 'org' THEN
      PERFORM org_feed_append(OLD.org_id, 4, 'project', OLD.id, OLD.user_id, NULL, NULL, NULL);
      -- A delete that cascades to its chats finds no project for them to
      -- follow, so the ones that did are reported here, before they go.
      FOR c IN SELECT id, user_id FROM chats
               WHERE project_id = OLD.id AND visibility = 'project' AND org_id = OLD.org_id ORDER BY id LOOP
        PERFORM org_feed_append(OLD.org_id, 4, 'chat', c.id, c.user_id, OLD.id, NULL, NULL);
      END LOOP;
    END IF;
    RETURN OLD;
  END IF;
  IF OLD.visibility IS DISTINCT FROM NEW.visibility THEN
    IF NEW.visibility = 'org' THEN
      PERFORM org_feed_append(NEW.org_id, 1, 'project', NEW.id, NEW.user_id, NULL, NEW.name, NULL);
    ELSE
      PERFORM org_feed_append(OLD.org_id, 2, 'project', OLD.id, OLD.user_id, NULL, NULL, NULL);
    END IF;
  ELSIF NEW.visibility = 'org' AND OLD.name IS DISTINCT FROM NEW.name THEN
    PERFORM org_feed_append(NEW.org_id, 3, 'project', NEW.id, NEW.user_id, NULL, NEW.name, NULL);
  END IF;
  IF OLD.visibility IS NOT DISTINCT FROM NEW.visibility AND OLD.org_id IS NOT DISTINCT FROM NEW.org_id THEN
    RETURN NEW;
  END IF;
  IF OLD.visibility = 'org' AND (NEW.visibility IS DISTINCT FROM 'org' OR OLD.org_id IS DISTINCT FROM NEW.org_id) THEN
    PERFORM org_feed_lock(OLD.org_id);
    FOR c IN SELECT id, user_id FROM chats
             WHERE project_id = OLD.id AND visibility = 'project' AND org_id = OLD.org_id ORDER BY id LOOP
      PERFORM org_feed_append(OLD.org_id, 2, 'chat', c.id, c.user_id, OLD.id, NULL, NULL);
    END LOOP;
  END IF;
  IF NEW.visibility = 'org' AND (OLD.visibility IS DISTINCT FROM 'org' OR OLD.org_id IS DISTINCT FROM NEW.org_id) THEN
    PERFORM org_feed_lock(NEW.org_id);
    FOR c IN SELECT id, user_id, title FROM chats
             WHERE project_id = NEW.id AND visibility = 'project' AND org_id = NEW.org_id ORDER BY id LOOP
      PERFORM org_feed_append(NEW.org_id, 1, 'chat', c.id, c.user_id, NEW.id, c.title, NULL);
    END LOOP;
  END IF;
  RETURN NEW;
END $$;

-- As 20261112195259's, with "shared" meaning what org_feed_chat_shared says.
CREATE OR REPLACE FUNCTION org_feed_chat_activity() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  c record;
  org text;
BEGIN
  SELECT org_id INTO org FROM chats WHERE id = NEW.chat_id;
  IF NOT FOUND OR org IS NULL OR org = '' THEN
    RETURN NULL;
  END IF;
  PERFORM 1 FROM update_stream_counters WHERE stream_kind = 'org' AND stream_id = org FOR UPDATE;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  SELECT id, org_id, user_id, project_id, title, visibility INTO c FROM chats WHERE id = NEW.chat_id;
  IF FOUND AND c.org_id = org AND org_feed_chat_shared(c.visibility, c.project_id, c.org_id) THEN
    PERFORM org_feed_append(c.org_id, 3, 'chat', c.id, c.user_id, c.project_id, c.title, NEW.data);
  END IF;
  RETURN NULL;
END $$;

-- The WHEN clauses keep a private chat, which is nearly every chat, from
-- calling a function at all.
CREATE OR REPLACE TRIGGER org_feed_chats_update AFTER UPDATE OF visibility, title, state, project_id, org_id ON chats
  FOR EACH ROW WHEN (OLD.visibility IS NOT NULL OR NEW.visibility IS NOT NULL) EXECUTE FUNCTION org_feed_chats();
CREATE OR REPLACE TRIGGER org_feed_chats_delete BEFORE DELETE ON chats
  FOR EACH ROW WHEN (OLD.visibility IS NOT NULL) EXECUTE FUNCTION org_feed_chats();
CREATE CONSTRAINT TRIGGER org_feed_chats_insert AFTER INSERT ON chats
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW WHEN (NEW.visibility IS NOT NULL) EXECUTE FUNCTION org_feed_chats_born();
CREATE OR REPLACE TRIGGER org_feed_projects_update AFTER UPDATE OF visibility, name, org_id ON projects
  FOR EACH ROW EXECUTE FUNCTION org_feed_projects();
