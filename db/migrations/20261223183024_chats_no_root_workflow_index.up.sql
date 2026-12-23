-- forge:backward-compatible — additive index; previous releases never read it

-- Migration: chats_no_root_workflow_index
--
-- A run with no root workflow row lists as queued. The run list filtered by
-- state starts from the workflows in the states asked for
-- (internal/store/run_list_repo_ext.go), which cannot find these, so it looks
-- them up here. Without this index that lookup reads every chat of the account
-- (184k for the largest in prod, 2026-12-23).
--
-- Partial: every chat is created with its root workflow, in one transaction, so
-- the index is empty in prod and creating a chat writes nothing to it.
--
-- A build that fails leaves the index INVALID, and IF NOT EXISTS then skips
-- it: drop it with DROP INDEX CONCURRENTLY idx_chats_no_root_workflow, then
-- run this statement again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chats_no_root_workflow ON public.chats (user_id)
    WHERE workflow_id IS NULL;
