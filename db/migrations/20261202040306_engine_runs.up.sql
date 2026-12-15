-- forge:backward-compatible — a new table only reliant.engine.v1's EngineRunService reads and writes; the previous release never names it.

-- Migration: engine_runs
-- Created: 2026-12-02T00:23:09Z
--
-- One row per run started through Reliant Engine (reliant.engine.v1
-- EngineRunService.StartRun; dev-docs/design/reliant-engine.md §3.3): what
-- Engine knows of a run that the run itself (the workflows row) does not. The
-- run is the workflows row; this is its Engine record:
--
--   user_id   the app that started it (an org's service account, D2), whose
--             runs ListRuns lists;
--   org_id    the org it was started in, which holds the Engine entitlement;
--   end_user  the app's own opaque id for the end user it was started for
--             (D3). The end-user principal (engine_end_users) is a separate
--             table; until a run carries its id this is the attribution;
--   metadata  the app's bounded tags (at most 32 string pairs, checked by
--             the handler), filtered by ListRuns through the GIN index.
--
-- It cascades with its run: a project delete and an account purge remove the
-- workflows, and with them these rows (the purge also deletes by user_id). The
-- table is new and empty, so the indexes need no CONCURRENTLY.
CREATE TABLE engine_runs (
    run_id text NOT NULL,
    user_id text NOT NULL,
    org_id text NOT NULL,
    workflow text NOT NULL,
    end_user text,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamp with time zone NOT NULL,
    CONSTRAINT engine_runs_pkey PRIMARY KEY (run_id),
    CONSTRAINT engine_runs_run_id_fkey FOREIGN KEY (run_id) REFERENCES workflows (id) ON DELETE CASCADE,
    CONSTRAINT engine_runs_org_id_check CHECK (org_id <> ''),
    CONSTRAINT engine_runs_end_user_check CHECK (end_user IS NULL OR (end_user <> '' AND octet_length(end_user) <= 1024)),
    CONSTRAINT engine_runs_metadata_check CHECK (jsonb_typeof(metadata) = 'object')
);
COMMENT ON TABLE engine_runs IS 'forge:no-entity';
COMMENT ON COLUMN engine_runs.user_id IS 'forge:owner';

-- ListRuns: the caller's runs in its org, newest first, keyset-paged.
CREATE INDEX engine_runs_list ON engine_runs (user_id, org_id, created_at DESC, run_id DESC);
-- ListRuns narrowed to one end user.
CREATE INDEX engine_runs_end_user ON engine_runs (user_id, org_id, end_user, created_at DESC, run_id DESC) WHERE end_user IS NOT NULL;
-- ListRuns narrowed by metadata (metadata @> filter).
CREATE INDEX engine_runs_metadata ON engine_runs USING gin (metadata jsonb_path_ops);
