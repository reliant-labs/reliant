-- forge:backward-compatible — a nullable column with no default (a catalog-only change) that the previous release never reads or writes; nothing is backfilled.

-- Migration: messages_owner_verified
--
-- Whether the send path checked that the chat's owner wrote this message
-- themselves, not a machine holding the owner's credential. An owner's name
-- on a row (author_name) does not show it: releases before this column
-- stamped a machine's send with it too, and may still run beside this one
-- during a rollout. The approvals setting skip_all acts on the owner's word
-- (store.OwnerPromptedLast), so it needs a mark those releases cannot write.
-- NULL, on every older row and every row another release writes, is not
-- verified.
ALTER TABLE messages
    ADD COLUMN owner_verified boolean;

COMMENT ON COLUMN messages.owner_verified IS
    'True when the send path checked that the chat owner sent this message themselves, not a machine with their credential; NULL otherwise and on older rows.';
