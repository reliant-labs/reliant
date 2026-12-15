-- forge:backward-compatible — validates the end_user_id foreign keys on existing rows; every existing row has end_user_id NULL, which satisfies them, and nothing is written.

-- Migration: engine_end_users_fk_validate
-- Created: 2026-12-01T23:09:10Z
--
-- 20261201230911_engine_end_users added chats_end_user_id_fkey and
-- workflows_end_user_id_fkey NOT VALID. Validate them here, in their own
-- transaction: VALIDATE CONSTRAINT on a foreign key holds SHARE UPDATE
-- EXCLUSIVE on the referencing table (and ROW SHARE on engine_end_users),
-- which blocks neither reads nor writes while it scans.
--
-- Post-deploy verification (prod, once the release carrying this file is
-- deployed): both constraints are validated (true):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify end_user_id foreign keys validated" \
--     "SELECT conname, convalidated FROM pg_constraint WHERE conname IN ('chats_end_user_id_fkey', 'workflows_end_user_id_fkey')"
--
-- Rollback: none needed. The columns are nullable and the previous release
-- never names them.
SET LOCAL lock_timeout = '5s';
ALTER TABLE chats VALIDATE CONSTRAINT chats_end_user_id_fkey;
ALTER TABLE workflows VALIDATE CONSTRAINT workflows_end_user_id_fkey;
