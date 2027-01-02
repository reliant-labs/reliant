-- forge:backward-compatible — one new column with a constant default (a catalog change, no rewrite). The previous release never names it: its inserts get 'viewer', and it reads every row as a viewer.

-- Migration: project_members_role
-- Created: 2027-01-02T04:30:00Z
--
-- A person on a project has a role (core.ProjectRole): 'viewer' reads it,
-- 'owner' owns it. The first owner is projects.user_id and needs no row; the
-- other owners are rows. Nothing writes 'owner' yet.
--
-- A third role later widens the CHECK. A server that does not know a role
-- reads it as viewer.
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_members
    ADD COLUMN role text NOT NULL DEFAULT 'viewer'
        CONSTRAINT project_members_role_check CHECK (role IN ('viewer', 'owner'));

COMMENT ON TABLE project_members IS
    'People on a project: a viewer reads it, an owner owns it. The first owner is projects.user_id and needs no row. Decided on only in internal/authz.';
