-- forge:backward-compatible — adds one nullable column with no default; the previous release never names it, its inserts leave it NULL and its updates list their columns. An ORG group saved by this release is stored with visibility 'private', so after a rollback its creator alone sees it, and any save the previous release makes leaves it private: too closed, never too open.

-- Migration: project_groups_folder_saved_at
-- Created: 2027-01-01T06:02:39Z
--
-- A group is a folder (ProjectGroupService): seen by the org members who can
-- read a project in it, not by the whole org. The previous release shows an
-- 'org' group's name to every member of the org, and any member may now make
-- one, so none is stored any more: a request for ORG is visibility 'private'
-- with folder_saved_at equal to updated_at, which every reader takes as ORG
-- (internal/store project_group_repo_ext.go, internal/accountpurge). Rows
-- stored 'org' stay as they are until saved.
--
-- A timestamp rather than a flag: the previous release saves a group without
-- naming this column, and stamps updated_at, so its save ends the equality. A
-- group its owner made private there, or changed in any way, reads as
-- private here too.

ALTER TABLE project_groups
    ADD COLUMN folder_saved_at timestamptz;

COMMENT ON COLUMN project_groups.folder_saved_at IS
    'Set, equal to updated_at, on an ORG group stored with visibility ''private'', so a release before folders shows it to its creator alone. Read visibility as ''org'' only while the two are equal.';
