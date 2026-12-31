-- forge:backward-compatible — a trigger that empties the title and data of a deleted project's feed rows; the previous release reads a row without them as it reads a marker's.

-- Migration: org_feed_empty_deleted_projects
-- Created: 2026-12-31T08:48:41Z
--
-- Deleting a project empties the title and data of its org feed rows, as
-- org_feed_chats_empty does for a chat's. A file of its own, so this
-- transaction never holds the lock on chats while waiting for the one on
-- projects.
SET LOCAL lock_timeout = '5s';

CREATE TRIGGER org_feed_projects_empty AFTER DELETE ON projects
  REFERENCING OLD TABLE AS gone
  FOR EACH STATEMENT EXECUTE FUNCTION org_feed_empty_deleted('project');
