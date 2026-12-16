-- forge:backward-compatible — adds only an index; previous releases keep working unchanged.
-- Build outside the column/trigger transaction to avoid holding its table lock during the scan.
CREATE INDEX CONCURRENTLY chat_projects_worktree ON chat_projects (worktree_id) WHERE worktree_id IS NOT NULL;

