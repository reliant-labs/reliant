-- forge:backward-compatible — adds a nullable column and one with a constant default (a catalog change, no rewrite); the previous release names neither, so its rows read as "no chat recorded" and "person not deleted", which is what they are.

-- Migration: connection_events_chat
--
-- chat_id is the chat whose run used the connection. The server reads it from
-- the run; no client states it. NULL: the use had no chat (a poll, a person's
-- own act), its chat was deleted for good, its person's account was deleted,
-- or the row is older than this column. It has no foreign key: the row
-- outlives the chat, and deleting a chat for good clears it here. run_id stays
-- then, because it groups what one run did; for a chat's main run it is the
-- chat's own id.
--
-- person_deleted marks a row of an organization's connection whose person
-- deleted their account. Such a row stays, and nothing in it names them or
-- leads to them. Rows of a personal connection are deleted instead. What a
-- kept row still holds:
--
--   kept       id, connection_id, kind, at, method, http_status, outcome,
--              reason (a code), and the host of a request that was sent (one
--              of the hosts the connection was saved with)
--   emptied    user_id ('')
--   shortened  actor: 'user:<id>' to 'user', 'trigger:<id>' to 'trigger'
--   cleared    chat_id; run_id (a top-level run's id IS its chat's id);
--              node_id and tool_call_id (they lead into that run); grant_id
--              (the grant names who gave it); principal (names a workflow, a
--              project and a path); the host of a refused request (any text)
--
-- A row written after the account was deleted is treated the same.
--
-- Rollback: none needed.
ALTER TABLE connection_events
    ADD COLUMN chat_id text,
    ADD COLUMN person_deleted boolean NOT NULL DEFAULT false;
