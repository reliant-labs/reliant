-- forge:backward-compatible — no statement of the previous release filters or orders user_updates by entity_type or entity_id, so none reads this index.

-- Migration: drop_user_updates_entity_index
--
-- idx_user_updates_entity (entity_type, entity_id) has no reader: the ledger is
-- read by user (the replay) and deleted by user, project, worktree and chat,
-- and its foreign keys are on the last three. In prod (2026-12-24) it was 47MB,
-- written on every user update, and scanned 4 times since 2026-09-02.
--
-- CONCURRENTLY, alone in its file and IF EXISTS, for the reasons in
-- 20261226132225_drop_user_updates_poll_index.
--
-- Undo by recreating the index CONCURRENTLY in a new migration, as
-- dev-docs/redundant-index-drop-rollout.md describes.
DROP INDEX CONCURRENTLY IF EXISTS public.idx_user_updates_entity;
