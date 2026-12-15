-- forge:backward-compatible — a new table; the previous release never reads or writes it, and leaves it intact on rollback.

-- Migration: project_hosted_apps
--
-- Every hosted app belongs to a project (owner, 2026-12-14; the design is
-- control-plane#5047, §2). One row per hosted app, keyed
-- by the app's identity in its org (org_id, app_name): the project that OWNS
-- it. Other projects still show the app when their forge.yaml names it (the
-- computed link, internal/handlers/project/project_app_link.go); this row is
-- what deleting a project deletes and what the Projects list shows for an
-- app no code names.
--
-- A row is valid only while its project is in the app's org (projects.org_id
-- = org_id): a project moved to another org keeps its rows, ignored, and the
-- next link of the app replaces them. hosted_app_id is control-plane's
-- hosted_projects.id; a row whose id differs from the requesting app's is a
-- reused name (a new app) and is replaced; NULL (written by the v1
-- ensure-for-app route, which has no id) adopts the next one. Purging the
-- project drops its rows (ON DELETE CASCADE); merging projects re-points
-- them (store.MergeProjects).
--
-- Written by store.LinkAppToProject (POST /internal/projects/link-app) and
-- store.EnsureProjectForApp (v1), under the advisory lock
-- org-app-project:<org>:<app>, taken first.
CREATE TABLE project_hosted_apps (
    org_id          TEXT NOT NULL CHECK (org_id <> ''),
    app_name        TEXT NOT NULL CHECK (app_name <> ''),
    hosted_app_id   TEXT,
    project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    linked_by       TEXT NOT NULL CHECK (linked_by IN ('checkout', 'remote', 'name', 'created')),
    -- The project was made for this app (no checkout; for a local folder,
    -- no repo): how a deploy-made project is told apart.
    created_project BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (org_id, app_name)
);
CREATE INDEX idx_project_hosted_apps_project ON project_hosted_apps (project_id);
COMMENT ON TABLE project_hosted_apps IS 'forge:no-entity';
