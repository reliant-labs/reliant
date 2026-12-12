-- forge:backward-compatible — additive table the previous release does not read; leave it intact on rollback. Application rollback requires reconciling remote schedules and pending compensation BEFORE reverting the compatible worker: see dev-docs/project-app-deletion-rollout.md. Waiting rows do not protect apps from remote purge.

-- Migration: project_app_deletions
--
-- Deleting a project deletes the hosted forge apps it holds (owner, 2026-12-10):
-- control-plane schedules each app's deletion, with its own 7-day grace, through
-- ProjectAppDeletionInternalService. This is reliant's outbox for those calls,
-- one row per (project, app): what the project's delete, restore or immediate
-- purge wants for the app (want), and whether control-plane has answered
-- (state). The handler tries each row once in the request; a row control-plane
-- could not be reached for stays pending and the worker
-- (internal/app ProjectAppDeletions) retries it until it answers, so a delete
-- is never dropped.
--
-- No foreign key to projects: the rows outlive the project's purge, which is
-- when an app's own purge may still be pending.

CREATE TABLE project_app_deletions (
    project_id      text NOT NULL,
    app             text NOT NULL,
    org_id          text NOT NULL,
    -- control-plane's idempotency key for this delete of the project
    -- (project-delete:<project_id>:<delete_after unix>).
    request_key     text NOT NULL,
    -- The person whose delete, restore or purge this is (the IdP subject).
    actor_user_id   text NOT NULL,
    project_name    text NOT NULL DEFAULT '',
    want            text NOT NULL,
    state           text NOT NULL DEFAULT 'pending',
    -- What control-plane answered (projectappdelete.Status), and its message.
    outcome         text NOT NULL DEFAULT '',
    message         text NOT NULL DEFAULT '',
    purge_after     timestamp with time zone,
    -- Bumped whenever want changes: an attempt's answer is written only to
    -- the version it was made for.
    version         integer NOT NULL DEFAULT 1,
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at      timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, app),
    CONSTRAINT project_app_deletions_want CHECK (want IN ('deleted', 'restored', 'purge_now')),
    CONSTRAINT project_app_deletions_state CHECK (state IN ('pending', 'done', 'refused'))
);

CREATE INDEX project_app_deletions_due ON project_app_deletions (next_attempt_at) WHERE state = 'pending';

COMMENT ON TABLE project_app_deletions IS
    'The hosted apps a project''s delete, restore or immediate purge asked control-plane to delete, cancel or purge, until control-plane answers.';
