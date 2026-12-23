-- forge:backward-compatible — adds one column with a constant default (false); the previous release never names it, its inserts take the default and its updates list their columns, so after a rollback the flag simply waits unused and no project is shared by it.

-- Migration: project_groups_share_added_projects
-- Created: 2026-12-22T22:50:59Z
--
-- A group's "Share projects added to this group later" (ProjectGroup
-- .share_added_projects): while it is on, an explicit org group shares each
-- project an editor adds to it that the editor OWNS, in the transaction of
-- the member change, through the share path SetProjectVisibility takes
-- (internal/authz ProjectShareChange, store ApplyShareChange: share_events and
-- the org feed). It never shares a project the editor does not own, and
-- turning it off unshares nothing. false for every existing group.
--
-- A constant default is a catalog-only change (PostgreSQL 11+): no rewrite.

ALTER TABLE project_groups
    ADD COLUMN share_added_projects boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN project_groups.share_added_projects IS
    'An explicit org group shares each project an editor adds that the editor owns (share_events records each). Never unshares; false by default.';
