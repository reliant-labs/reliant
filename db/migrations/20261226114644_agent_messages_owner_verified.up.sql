-- forge:backward-compatible — a nullable column with no default (a catalog-only change) that the previous release never reads or writes; nothing is backfilled.

-- Migration: agent_messages_owner_verified
--
-- messages.owner_verified for a message queued into a running thread: the
-- drain copies it to the row it saves, as it does the author. A worker that
-- predates the column copies nothing, which reads as not verified.
ALTER TABLE agent_messages
    ADD COLUMN owner_verified boolean;

COMMENT ON COLUMN agent_messages.owner_verified IS
    'True when the send path checked that the chat owner queued this message themselves; copied to messages.owner_verified on drain. NULL otherwise.';
