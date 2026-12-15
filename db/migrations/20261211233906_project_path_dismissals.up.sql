-- forge:backward-compatible — adds a table only this release reads and writes; the previous release never reads it, so after a rollback a deleted project's folder is merely re-created as a project by a machine's report, as it was before this table existed.

-- Migration: project_path_dismissals
--
-- Deleting a project leaves its folders on the user's machines (removing the
-- code is opt-in), and a machine keeps reporting them: its config watcher
-- pushes snapshots for every project path it was asked to watch, and its
-- connect announces the folder it runs in. The daemon gateway reads a
-- reported path with no project as a new folder and creates a project for it
-- (ensureOwnedProjectForPath). While a deleted project waits out its restore
-- window its row still answers for the path, but once the purge removes the
-- row nothing remembers the delete, and the next report brings the project
-- back under a new id: the "deleted projects stay in the project filter" the
-- owner hit (2026-12-10).
--
-- A dismissal is that memory: the purge of a project the user deleted records
-- its creation path and every machine checkout path, per (user, org), and the
-- gateway never creates a project for a dismissed path again. It still finds
-- an existing project there (another one attached to the folder, or one
-- created at it). An explicit create of a project at the path deletes the
-- dismissal in the same transaction.

CREATE TABLE project_path_dismissals (
    user_id      text NOT NULL,
    -- The deleted project's org; '' for a project with no org.
    org_key      text NOT NULL,
    path         text NOT NULL,
    dismissed_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, org_key, path)
);

COMMENT ON TABLE project_path_dismissals IS
    'A folder whose project the user deleted: a machine''s report of this path never creates a project again until the user creates one there.';
