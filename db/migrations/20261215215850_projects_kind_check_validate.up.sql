-- forge:backward-compatible — validates existing rows against the CHECK 20261215014404 added NOT VALID; projects.kind is new, so every existing row is NULL and holds, and nothing is written.

-- Migration: projects_kind_check_validate
-- Created: 2026-12-15T03:43:54Z
--
-- 20261215215848_engine_app_projects added projects_kind_check NOT VALID, so
-- its ACCESS EXCLUSIVE lock on projects covered only catalog changes. Validate
-- it here, in its own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE
-- EXCLUSIVE, which does not block project reads or writes while it scans.
-- lock_timeout bounds the wait for it.
--
-- Every row is either older than projects.kind (NULL) or written by
-- store.EnsureEngineAppProject ('engine_app'), so the CHECK holds. A failed
-- VALIDATE fails this migration and the deploy, and leaves the NOT VALID
-- CHECK enforcing new and updated rows.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify projects_kind_check validated" \
--     "SELECT convalidated FROM pg_constraint WHERE conrelid = 'public.projects'::regclass AND conname = 'projects_kind_check'"
--   (convalidated = true)
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects VALIDATE CONSTRAINT projects_kind_check;
