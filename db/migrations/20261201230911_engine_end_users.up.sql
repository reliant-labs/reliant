-- forge:backward-compatible — adds a new table and two nullable columns (NULL is "no end user": every row today and every row an old binary writes), with NOT VALID foreign keys, teaches the run-insert trigger to copy the chat's end user as it copies its org (unchanged for every row the previous release writes), and appends end_user_id at the END of chats_with_activity; the previous release never names them, and every view column it reads keeps its name, position and type.

-- Migration: engine_end_users
-- Created: 2026-12-01T23:09:10Z
--
-- Reliant Engine's END USER (dev-docs/design/reliant-engine.md §4.2, D3): a
-- customer's own user, under the customer's org, keyed by the customer's id
-- for them (external_id). It is created on first use (an Engine StartRun
-- naming an end user, or EngineEndUserService.UpsertEndUser) and is what an
-- end-user session token is bound to: such a token reaches only the chats and
-- runs whose end_user_id is its end user (internal/authz, "END USERS").
--
-- metadata is a bounded tag map for the customer's own dimensions (plan,
-- region, ...); it is never a security boundary. The service bounds it to 16
-- keys of at most 256 characters each, with values of at most 256 characters
-- (internal/endusers); the CHECKs below are the backstop.
--
-- chats.end_user_id and workflows.end_user_id attribute a chat and a run to
-- the end user it was started for. ON DELETE SET NULL: deleting an end user
-- (EngineEndUserService.DeleteEndUser) removes the attribution, and the chats and
-- runs stay the app's. Both foreign keys are added NOT VALID, so the ACCESS
-- EXCLUSIVE lock on chats and workflows covers only the catalog change (every
-- existing row is NULL); 20261201230912_engine_end_users_fk_validate validates
-- them, and 20261201230913 / 20261201230914 add the lookup indexes
-- CONCURRENTLY, each in a file of its own.
--
-- lock_timeout bounds the wait behind a long transaction: the migration fails
-- after 5s and the next deploy retries it.
SET LOCAL lock_timeout = '5s';

CREATE TABLE engine_end_users (
    id text PRIMARY KEY,
    org_id text NOT NULL,
    external_id text NOT NULL,
    display_name text,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT engine_end_users_id_length CHECK (char_length(id) BETWEEN 1 AND 128),
    CONSTRAINT engine_end_users_org_id_not_blank CHECK (org_id <> ''),
    CONSTRAINT engine_end_users_external_id_length CHECK (char_length(external_id) BETWEEN 1 AND 256),
    CONSTRAINT engine_end_users_display_name_length CHECK (display_name IS NULL OR char_length(display_name) <= 256),
    CONSTRAINT engine_end_users_metadata_object CHECK (jsonb_typeof(metadata) = 'object'),
    CONSTRAINT engine_end_users_metadata_size CHECK (octet_length(metadata::text) <= 16384),
    CONSTRAINT engine_end_users_org_external_id_key UNIQUE (org_id, external_id)
);
COMMENT ON TABLE engine_end_users IS
    'Reliant Engine end users: a customer''s own users under the customer''s org (control-plane organizations.id), keyed by the customer''s id for them. An end-user session token reaches only the chats and runs attributed to its end user.';
COMMENT ON COLUMN engine_end_users.external_id IS
    'The customer''s own id for the end user; unique within the org.';
COMMENT ON COLUMN engine_end_users.metadata IS
    'A bounded tag map (at most 16 keys, 256 characters per key and value) for the customer''s own dimensions. Never a security boundary.';

ALTER TABLE chats
    ADD COLUMN end_user_id text,
    ADD CONSTRAINT chats_end_user_id_fkey FOREIGN KEY (end_user_id)
        REFERENCES engine_end_users (id) ON DELETE SET NULL NOT VALID;
COMMENT ON COLUMN chats.end_user_id IS
    'The Engine end user (engine_end_users.id) the chat was started for; NULL for every other chat. An end-user session token reaches only its own end user''s chats.';

ALTER TABLE workflows
    ADD COLUMN end_user_id text,
    ADD CONSTRAINT workflows_end_user_id_fkey FOREIGN KEY (end_user_id)
        REFERENCES engine_end_users (id) ON DELETE SET NULL NOT VALID;
COMMENT ON COLUMN workflows.end_user_id IS
    'The Engine end user (engine_end_users.id) the run was started for: its chat''s, filled on insert (workflows_inherit_chat_org). NULL for every other run. Authorization reads the run''s chat; this is attribution.';

-- A run inherits its chat's end user as it inherits its chat's org
-- (20261110033439_org_id_workflows_triggers_runs): the same BEFORE INSERT
-- trigger, still one primary-key read of the chat per inserted run, so every
-- run of an end user's chat (the root and each child a node spawns) is
-- attributed without its writer naming it. A writer that names either keeps
-- it. The previous release's inserts get the same org they got before, and an
-- end user only from a chat this release attributed.
CREATE OR REPLACE FUNCTION workflows_inherit_chat_org() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 chat_org text;
 chat_end_user text;
BEGIN
 IF NEW.org_id IS NULL OR NEW.end_user_id IS NULL THEN
   SELECT c.org_id, c.end_user_id INTO chat_org, chat_end_user FROM chats c WHERE c.id = NEW.chat_id;
   NEW.org_id := COALESCE(NEW.org_id, chat_org);
   NEW.end_user_id := COALESCE(NEW.end_user_id, chat_end_user);
 END IF;
 RETURN NEW;
END $$;

-- 20261130092001_chat_project_group's view with chats.end_user_id appended
-- as the LAST column. CREATE OR REPLACE VIEW may only add columns at the end,
-- so every existing column keeps its name, position and type, and the
-- previous release's reads are unchanged. (CREATE OR REPLACE keeps the view's
-- and its columns' comments.)
CREATE OR REPLACE VIEW chats_with_activity AS
SELECT
    base.id,
    base.title,
    base.project_id,
    base.user_id,
    base.state,
    base.workflow_id,
    base.run_id,
    base.created_at,
    base.updated_at,
    base.last_active,
    base.worktree_id,
    base.workflow_name,
    base.selected_presets,
    base.archived_worktree_name,
    base.unread,
    base.active_daemon_id,
    base.adopted_at,
    base.daemon_blocked_at,
    base.no_machine,
    base.queued_for_machine_at,
    base.last_message_at,
    base.activity,
    base.root_workflow_state,
    base.root_workflow_stop_reason,
    base.launch_kind,
    base.trigger_id,
    (
        COALESCE(base.origin, chat_origin_of_launch_kind(base.launch_kind)) = 1
        OR base.adopted_at IS NOT NULL
    ) AS list_in_sidebar,
    (CASE
        WHEN base.root_workflow_state IS NULL OR base.root_workflow_state = 1 THEN 1
        WHEN base.root_workflow_state = 2 THEN
            CASE base.activity WHEN 2 THEN 3 WHEN 5 THEN 8 ELSE 2 END
        WHEN base.root_workflow_state = 3 AND base.root_workflow_stop_reason = 3 THEN 4
        WHEN base.root_workflow_state = 3 AND base.root_workflow_stop_reason = 1 THEN 5
        WHEN base.root_workflow_state = 3 AND base.root_workflow_stop_reason = 2 THEN 6
        WHEN base.root_workflow_state = 3 AND base.root_workflow_stop_reason = 4 THEN 7
        ELSE 0
    END)::integer AS display_state,
    base.usage_limit_resumes_at,
    base.usage_limit_provider,
    base.usage_limit_probing,
    base.working_threads,
    COALESCE(base.origin, chat_origin_of_launch_kind(base.launch_kind)) AS origin,
    base.org_id,
    base.visibility,
    base.shared_at,
    base.app_name,
    base.project_group_id,
    base.end_user_id
FROM (
    SELECT
        c.id,
        c.title,
        c.project_id,
        c.user_id,
        c.state,
        c.workflow_id,
        c.run_id,
        c.created_at,
        c.updated_at,
        c.last_active,
        c.worktree_id,
        c.workflow_name,
        c.selected_presets,
        c.archived_worktree_name,
        c.unread,
        c.active_daemon_id,
        c.adopted_at,
        c.daemon_blocked_at,
        c.no_machine,
        c.queued_for_machine_at,
        (SELECT MAX(m.created_at) FROM messages m WHERE m.chat_id = c.id) AS last_message_at,
        (CASE
            WHEN (
                SELECT true FROM pending_input_gates g
                WHERE g.chat_id = c.id AND g.live
                LIMIT 1
            ) THEN 2
            WHEN (
                SELECT true FROM workflows w
                WHERE w.chat_id = c.id AND w.state = 2
                LIMIT 1
            ) THEN
                CASE
                    WHEN c.daemon_blocked_at IS NOT NULL THEN 5
                    WHEN ul.resume_at IS NOT NULL THEN 7
                    ELSE 1
                END
            WHEN c.queued_for_machine_at IS NOT NULL THEN 6
            WHEN (
                SELECT MAX(w.completed_at) FILTER (WHERE w.stop_reason = 2)
                     > COALESCE(MAX(w.completed_at) FILTER (WHERE w.stop_reason = 1), '-infinity'::timestamptz)
                FROM workflows w
                WHERE w.chat_id = c.id AND w.state = 3 AND w.stop_reason IN (1, 2)
            ) THEN 3
            WHEN (
                SELECT true FROM workflows w
                WHERE w.chat_id = c.id AND w.state = 3 AND w.stop_reason = 3
                LIMIT 1
            ) THEN 4
            ELSE 0
        END)::integer AS activity,
        rw.state AS root_workflow_state,
        rw.stop_reason AS root_workflow_stop_reason,
        (
            SELECT te.kind FROM trigger_events te
            WHERE te.chat_id = c.id
            ORDER BY te.created_at ASC, te.id ASC
            LIMIT 1
        ) AS launch_kind,
        (
            SELECT te.trigger_id FROM trigger_events te
            WHERE te.chat_id = c.id
            ORDER BY te.created_at ASC, te.id ASC
            LIMIT 1
        ) AS trigger_id,
        ul.resume_at AS usage_limit_resumes_at,
        ul.provider AS usage_limit_provider,
        COALESCE(ul.reason = 'usage_limit_probe', false)::boolean AS usage_limit_probing,
        (
            SELECT count(DISTINCT w.thread)
            FROM workflows w
            WHERE w.chat_id = c.id
              AND w.state = 2
              AND NOT EXISTS (
                  SELECT 1 FROM pending_input_gates g
                  WHERE g.chat_id = c.id AND g.run_id = w.id
              )
              AND NOT EXISTS (
                  SELECT 1 FROM workflows ch
                  WHERE ch.parent_id = w.id AND ch.state = 2
              )
        )::integer AS working_threads,
        c.origin,
        c.org_id,
        c.visibility,
        c.shared_at,
        c.app_name,
        c.project_group_id,
        c.end_user_id
    FROM chats c
    LEFT JOIN workflows rw ON rw.id = c.workflow_id
    LEFT JOIN provider_backoff ul ON ul.thread_id = c.workflow_id
        AND ul.waiting_since IS NOT NULL
        AND ul.reason IN ('usage_limit', 'usage_limit_probe')
) base;
