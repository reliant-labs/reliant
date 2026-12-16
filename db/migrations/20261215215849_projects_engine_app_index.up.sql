-- forge:backward-compatible — additive partial unique index over a column the previous release never writes (every row it writes has kind NULL, outside the predicate).

-- Migration: projects_engine_app_index
-- Created: 2026-12-02T06:23:13Z
--
-- At most one Engine app project per service account: the key the first
-- Engine StartRun's get-or-create (store.EnsureEngineAppProject) inserts on
-- with ON CONFLICT DO NOTHING, so concurrent first starts share one project.
-- The column is new, so no existing row is in the predicate.
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod --reason "verify projects_engine_app_key" \
--     "SELECT indisvalid, indisready FROM pg_index WHERE indexrelid = 'public.projects_engine_app_key'::regclass"
-- An INVALID index is dropped with DROP INDEX CONCURRENTLY
-- projects_engine_app_key and rebuilt by re-running this statement.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS projects_engine_app_key ON public.projects USING btree (user_id) WHERE kind = 'engine_app';
