-- forge:backward-compatible — user_updates_user_id_sequence_number_key is a unique index on the same (user_id, sequence_number); every read the previous release makes through this one (MAX(sequence_number), the replay cursor, the account purge) is served by it, scanned in either direction.

-- Migration: drop_user_updates_poll_index
--
-- idx_user_updates_poll (user_id, sequence_number DESC) duplicates the unique
-- constraint user_updates_user_id_sequence_number_key (user_id,
-- sequence_number). A btree scans both directions, and every reader fixes
-- user_id by equality, so the column's sort direction never changes which index
-- can answer. In prod (2026-12-24) it was 457MB and a second index write on
-- every user update. chat_updates lost the same duplicate in 20261110160125.
--
-- CONCURRENTLY: reads and writes of user_updates go on while the api-server
-- runs this at boot. It is the file's only statement and says IF EXISTS, which
-- is what lets the migrator run it again: interrupted part-way it leaves the
-- index INVALID and the schema clean, and the next run finishes the drop.
--
-- Undo by recreating the index CONCURRENTLY in a new migration, as
-- dev-docs/redundant-index-drop-rollout.md describes.
DROP INDEX CONCURRENTLY IF EXISTS public.idx_user_updates_poll;
