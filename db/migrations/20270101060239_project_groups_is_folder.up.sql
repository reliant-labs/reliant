-- forge:backward-compatible — adds one column with a constant default (false); the previous release never names it, its inserts take the default and its updates list their columns. A group saved with it set is stored with visibility 'private', so after a rollback its creator alone sees it: too closed, never too open.

-- Migration: project_groups_is_folder
-- Created: 2027-01-01T06:02:39Z
--
-- A group is a folder (ProjectGroupService): seen by the org members who can
-- read a project in it, not by the whole org. The previous release shows an
-- 'org' group's name to every member of the org, and any member may now make
-- one, so none is stored any more: a request for ORG is visibility 'private'
-- with is_folder, which every reader of the column takes as ORG
-- (internal/store project_group_repo_ext.go, internal/accountpurge). Rows
-- stored 'org' stay as they are until saved.
--
-- A constant default is a catalog-only change (PostgreSQL 11+): no rewrite.
-- No CHECK ties is_folder to visibility: the previous release, which never
-- writes is_folder, may still save 'org' on such a row.

ALTER TABLE project_groups
    ADD COLUMN is_folder boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN project_groups.is_folder IS
    'An ORG group stored with visibility ''private'', so a release before folders shows it to its creator alone. Read it as ''org''.';
