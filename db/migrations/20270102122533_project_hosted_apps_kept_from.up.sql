-- forge:backward-compatible — three nullable columns the previous release never names; every row it writes leaves them NULL, and an app it leaves in the home a deletion gave it can be moved with SetAppProject.

-- Migration: project_hosted_apps_kept_from
--
-- A deleted project's app that stays (its deleter may not delete it) moves to
-- another project at once (store.RehomeKeptApps), and restoring the deleted
-- project brings it back (store.ReturnKeptApps). These say where it came from
-- and how it was linked there. Every other write of a link clears them, so an
-- app a person has moved since is left where they put it.
ALTER TABLE project_hosted_apps
    ADD COLUMN kept_from_project_id text REFERENCES projects (id) ON DELETE SET NULL,
    ADD COLUMN kept_from_linked_by text,
    ADD COLUMN kept_from_created_project boolean;

COMMENT ON COLUMN project_hosted_apps.kept_from_project_id IS
    'The deleted project this app was moved out of because it stays; restoring that project moves it back. NULL once anything else has written the link.';
