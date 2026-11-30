-- forge:backward-compatible — adds two new tables only this release reads and writes; the previous release never names them, so after a rollback groups simply wait unused and every chat keeps the projects it was started with (chat_projects).

-- Migration: project_groups
-- Created: 2026-11-30T09:19:58Z
--
-- Project groups (ProjectGroupService): named sets of projects that the
-- shell's switcher scopes to, and that a chat can be started on
-- (StartChatRequest.project_group_id, whose members are SNAPSHOTTED into
-- chat_projects at the start; nothing here is read by a running chat).
--
-- A group belongs to an org. visibility 'private' is its creator's alone;
-- 'org' is seen by every live member of org_id and edited by the org's
-- owners and admins (internal/authz project_group.go decides both). A group
-- with no org (a deployment without orgs) can only be private.
--
-- membership 'explicit' lists its projects in project_group_members, in
-- position order; 'tag_rule' selects every project whose projects.tags
-- (20261130091959_project_tags) overlaps tag_rule: an OR of `key:value` tags.
-- Either way the members are resolved per viewer on the server and
-- intersected with the projects the viewer may read: a group never widens
-- access, so a member row names a project, not a grant.
--
-- The tables are new and empty, so their indexes are built here, in the
-- transaction that creates them.
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE project_groups (
    id text PRIMARY KEY CHECK (id <> ''),
    -- NULL only in a deployment with no orgs (then the group is private).
    org_id text CHECK (org_id <> ''),
    created_by text NOT NULL CHECK (created_by <> ''),
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 100),
    visibility text NOT NULL DEFAULT 'private',
    membership text NOT NULL DEFAULT 'explicit',
    tag_rule text[] NOT NULL DEFAULT '{}',
    created_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- Mirrors core.ProjectGroupVisibility; an org group needs an org.
    CONSTRAINT project_groups_visibility_valid
        CHECK (visibility = 'private' OR (visibility = 'org' AND org_id IS NOT NULL)),
    -- Mirrors core.ProjectGroupMembership.
    CONSTRAINT project_groups_membership_valid
        CHECK (membership IN ('explicit', 'tag_rule')),
    CONSTRAINT project_groups_tag_rule_bounded
        CHECK (cardinality(tag_rule) <= 20)
);

-- ListProjectGroups: an org's shared groups, and a person's own in an org.
CREATE INDEX project_groups_org_visibility ON project_groups (org_id, visibility);
CREATE INDEX project_groups_created_by_org ON project_groups (created_by, org_id);

COMMENT ON TABLE project_groups IS
    'A named group of projects in an org: the shell''s scopes, and what a chat can be started on. Members are resolved per viewer and never widen access.';
COMMENT ON COLUMN project_groups.created_by IS
    'The user who created the group: a private group is theirs alone. An org group is edited by the org''s owners and admins.';
COMMENT ON COLUMN project_groups.visibility IS
    '''private'' (created_by alone) or ''org'' (every live member of org_id sees it; owners and admins edit it).';
COMMENT ON COLUMN project_groups.membership IS
    '''explicit'' (project_group_members, in position order) or ''tag_rule'' (every project whose tags overlap tag_rule).';
COMMENT ON COLUMN project_groups.tag_rule IS
    'A tag_rule group''s rule: a project is a member when it carries ANY of these key:value tags. Empty for an explicit group.';

CREATE TABLE project_group_members (
    group_id text NOT NULL REFERENCES project_groups (id) ON DELETE CASCADE,
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    PRIMARY KEY (group_id, project_id)
);

-- A purged project's rows go with it (the cascade), found by project.
CREATE INDEX project_group_members_project ON project_group_members (project_id);

COMMENT ON TABLE project_group_members IS
    'An explicit group''s projects, in position order. A row names a project, not a grant: each viewer sees only the members they may read.';
