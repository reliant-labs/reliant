-- forge:backward-compatible — data only: moves daily-brief triggers from acting_identity 'app' to 'owner', a value every release reads and writes; no schema changes.

-- forge:statement-timeout 5s — bound the single UPDATE's execution and trigger-row lock holding; cancellation rolls back the whole file and the migrator retries on the next run.
-- Migration: daily_brief_acts_as_owner
-- Created: 2026-12-23T22:24:44Z
--
-- Every daily brief (builtin://daily-brief) was created acting as the app,
-- the default for any new trigger on a deployment with the GitHub App. A run
-- acting as the app is not owner-private, so the brief's memory step
-- (internal/memory) refused to consolidate and every brief lost its memory.
-- The brief makes no GitHub writes, so the bot bought it nothing: new briefs
-- now default to the owner (actingIdentityFor in
-- internal/handlers/trigger/trigger.go), and this moves the existing ones.
-- The identity is read from the row at fire time, so no schedule needs
-- rescheduling. updated_at is left alone: no person edited these triggers.
UPDATE triggers
SET acting_identity = 'owner'
WHERE workflow = 'builtin://daily-brief'
  AND acting_identity = 'app';
