-- forge:backward-compatible — data only, no schema change. Every row written is one the previous release reads: its daily-brief declares the same `daily` trigger, its stored configs are left as they are (no new zone word for it to parse), and its daily_brief.choice settings are kept, so it never turns a brief on for somebody who has one or said no.

-- forge:statement-timeout 30s — a handful of rows; cancellation rolls the whole file back and the migrator retries on the next run.
-- Migration: daily_brief_becomes_activation
-- Created: 2026-12-24T05:53:35Z
--
-- The daily brief is now only a workflow (builtin://daily-brief) whose declared
-- `daily` trigger is on by default. The server used to create each person's
-- brief as a schedule of their own; those become activations of `daily`, the
-- row CreateTrigger writes for one. Enabled and paused stay as they are.
--
-- The rolling deploy. The stored config and the Temporal schedule are both left
-- alone here: a config is a projection of the declaration, and the trigger
-- reconciler rewrites it (and reschedules) from the declaration of whichever
-- release is running. This release's declaration says `timezone: owner`; the
-- previous release's names no zone, so while its api pods still run, or after
-- a rollback, a brief set to another zone runs at 08:00 UTC, until this
-- release reconciles it back. The previous release never reads "owner": this
-- release writes it only through that projection, which the previous release
-- overwrites with its own before it syncs.

-- 1. The person's time zone, from their brief's, when they have none. This
-- release's `timezone: owner` reads it; the previous release ignores it.
INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at)
SELECT gen_random_uuid()::text, z.user_id, NULL, 'timezone', z.zone, 'string', now(), now()
FROM (
    SELECT DISTINCT ON (user_id) user_id, config ->> 'timezone' AS zone
    FROM triggers
    WHERE workflow = 'builtin://daily-brief' AND kind = 'schedule'
      AND coalesce(config ->> 'timezone', '') NOT IN ('', 'UTC', 'Local', 'owner')
    ORDER BY user_id, updated_at DESC, id
) z
ON CONFLICT (user_id, key) WHERE project_id IS NULL DO NOTHING;

-- 2. The server-created rows (their own schedule, at exactly the declared
-- cron) become activations. A row with another time is the person's own
-- schedule and stays one. The message is cleared only when it is still the
-- declaration's prompt, so the declaration's is what runs; `sections` goes
-- back to the workflow's default. updated_at is left alone: nobody edited them.
UPDATE triggers
SET workflow_trigger = 'daily',
    message = CASE WHEN message = 'Write my daily brief.' THEN '' ELSE message END,
    params = params - 'sections'
WHERE workflow = 'builtin://daily-brief'
  AND kind = 'schedule'
  AND workflow_trigger IS NULL
  AND config -> 'cron' = '["0 8 * * 1-5"]'::jsonb
  AND coalesce(config ->> 'interval', '') = '';

-- 3. The marks this release reads, so the default is spent for everyone who
-- already answered. Whoever has a trigger of the workflow has it: marked here,
-- not at their first sign-in, so that deleting it on a previous-release pod
-- during the rollout is not followed by a new one.
INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at)
SELECT gen_random_uuid()::text, u.user_id, NULL, 'default_trigger.on:builtin://daily-brief#daily', 'true', 'bool', now(), now()
FROM (SELECT DISTINCT user_id FROM triggers WHERE workflow = 'builtin://daily-brief') u
ON CONFLICT (user_id, key) WHERE project_id IS NULL DO NOTHING;

-- Whoever said no, or had already been settled, and has no trigger of it now
-- is never given one.
INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at)
SELECT gen_random_uuid()::text, s.user_id, NULL, 'default_trigger.off:builtin://daily-brief#daily', 'true', 'bool', now(), now()
FROM settings s
WHERE s.key = 'daily_brief.choice' AND s.project_id IS NULL AND s.value <> 'auto'
  AND NOT EXISTS (SELECT 1 FROM triggers t WHERE t.user_id = s.user_id AND t.workflow = 'builtin://daily-brief')
ON CONFLICT (user_id, key) WHERE project_id IS NULL DO NOTHING;

-- A fork of the workflow scheduled under the brief's name was their brief
-- too: without the mark they would be given a second one.
INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at)
SELECT gen_random_uuid()::text, f.user_id, NULL, 'default_trigger.off:builtin://daily-brief#daily', 'true', 'bool', now(), now()
FROM (
    SELECT DISTINCT user_id FROM triggers
    WHERE kind = 'schedule' AND name = 'Daily brief' AND workflow <> 'builtin://daily-brief'
) f
WHERE NOT EXISTS (SELECT 1 FROM triggers t WHERE t.user_id = f.user_id AND t.workflow = 'builtin://daily-brief')
ON CONFLICT (user_id, key) WHERE project_id IS NULL DO NOTHING;

-- 4. The daily_brief.choice rows are for the previous release only now. Kept,
-- and 'auto' made 'kept': it reads 'auto' with no brief as a half-made one and
-- creates it again, which after a rollback would undo a delete made on this
-- release. A later release deletes them.
UPDATE settings
SET value = 'kept', updated_at = now()
WHERE key = 'daily_brief.choice' AND project_id IS NULL AND value = 'auto';

-- 5. Settings › Daily brief is gone: notices that linked to it open the
-- automations page.
UPDATE inbox_notices
SET link = '/workflows/automations'
WHERE link = '/settings/daily-brief';
