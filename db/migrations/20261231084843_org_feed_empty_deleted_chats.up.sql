-- forge:backward-compatible — a function and a trigger that empty the title and data of a deleted chat's feed rows; the previous release reads a row without them as it reads a marker's.

-- Migration: org_feed_empty_deleted_chats
-- Created: 2026-12-31T08:48:41Z
--
-- Deleting a chat empties the title and data of its org feed rows. The rows
-- stay, with their sequence numbers, so a client catching up from a cursor
-- sees a feed with no gaps.
--
-- After the statement, not per row: one UPDATE for everything a statement
-- deleted. Every writer of a feed row holds a lock on the chat or project row
-- until it commits, so the delete has waited for it and this sees its row.
--
-- CREATE TRIGGER blocks writes to chats until this commits; lock_timeout
-- bounds the wait for that lock, and the migrator tries again.
SET LOCAL lock_timeout = '5s';

CREATE FUNCTION org_feed_empty_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE org_updates SET title = NULL, data = '{}'
  WHERE resource_id = ANY(ARRAY(SELECT id FROM gone))
    AND resource_kind = TG_ARGV[0]
    AND (title IS NOT NULL OR data <> '{}');
  RETURN NULL;
END $$;

CREATE TRIGGER org_feed_chats_empty AFTER DELETE ON chats
  REFERENCING OLD TABLE AS gone
  FOR EACH STATEMENT EXECUTE FUNCTION org_feed_empty_deleted('chat');
