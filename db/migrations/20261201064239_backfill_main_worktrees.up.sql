-- forge:backward-compatible — data only: inserts the main worktree rows the previous release's ListWorktrees would itself create on its next read of these projects, in the same shape.

-- Migration: backfill_main_worktrees
-- Created: 2026-12-01T06:42:39Z
--
-- Every project has a main worktree (the main checkout, is_main). CreateProject
-- has always stored one, but projects a daemon discovered, projects created for
-- a forge app (EnsureProjectForApp) and projects added from a repository did
-- not; ListWorktrees then created it as it read (reliant#3444). Those paths
-- now store it when they create the project (store.EnsureMainWorktree), and
-- ListWorktrees no longer writes, so give one to every project that still has
-- none. In prod that was 25 of 135 projects on 2026-12-01.
--
-- The row is the one store.EnsureMainWorktree writes: named after the default
-- branch ("main" when the project has none), on the project's path, active.
-- A project scheduled for deletion admits no new worktree
-- (project_delete_admission), so it is skipped. ON CONFLICT DO NOTHING leaves a
-- project that has a live worktree of that name alone.

INSERT INTO worktrees (id, name, path, branch, base_branch, project_id, status, created_at, updated_at, last_active, is_main)
SELECT gen_random_uuid()::text, b.name, p.path, b.name, b.name, p.id, 1, now(), now(), now(), true
FROM projects p
CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(p.default_branch, ''), 'main') AS name) b
WHERE p.delete_after IS NULL
  AND NOT EXISTS (SELECT 1 FROM worktrees w WHERE w.project_id = p.id AND w.is_main AND w.deleted_at IS NULL)
ON CONFLICT DO NOTHING;
