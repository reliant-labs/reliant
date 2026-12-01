-- forge:backward-compatible — adds two nullable columns (NULL is "an ordinary project" and "not started by an Engine app": every row today and every row an old binary writes) and one CHECK that only constrains the new column; the previous release never names them.

-- Migration: engine_app_projects
-- Created: 2026-12-01T04:36:20Z
--
-- Reliant Engine's headless runs (dev-docs/design/reliant-engine.md §11,
-- slice 1).
--
-- projects.kind marks a project that is not a person's: NULL is an ordinary
-- project, 'engine_app' an Engine app's hidden "app project". A chat needs a
-- project (chats.project_id NOT NULL) and an Engine app (an org's service
-- account) usually has no repository, so the first Engine StartRun of a
-- service account creates one app project for it, with no repository, which
-- hosts every run it starts without naming a project. People's project lists,
-- sidebars and pickers never show a project with a kind
-- (store.ListProjects). At most one per service account:
-- 20261201043626_projects_engine_app_index.
--
-- chats.engine_app_id is the Engine app (the service-account user) that
-- started the chat through reliant.engine.v1's StartRun; NULL for every other
-- chat. The worker reads it on a run's root load to attribute the run's LLM
-- calls and node executions to the app (RunAttribution.EngineAppID). It is
-- written only on insert, and survives a change of the chat's owner.
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects
    ADD COLUMN kind text,
    ADD CONSTRAINT projects_kind_check CHECK (kind IS NULL OR kind = 'engine_app') NOT VALID;
COMMENT ON COLUMN projects.kind IS
    'NULL: an ordinary project. engine_app: a Reliant Engine app''s hidden app project (no repository), never listed to people.';

ALTER TABLE chats ADD COLUMN engine_app_id text;
COMMENT ON COLUMN chats.engine_app_id IS
    'The Reliant Engine app (service-account user id) that started the chat through reliant.engine.v1 StartRun; NULL for every other chat. Attribution only.';
