-- forge:backward-compatible — two new tables only the run-start limiter (internal/runlimit) reads and writes; older releases never touch them.

-- Migration: service_account_run_limits
--
-- Run-start limits for service-account keys (dev-docs/design/reliant-engine.md
-- §8.3): how many runs one key, and one org's keys together, may start per
-- minute and keep active at once. A person's credential is never limited here.

-- One row per run start a service-account key was admitted to make. The
-- admission writes it (run_id NULL) under the org's advisory lock, after
-- counting the rows before it; the start binds run_id once the run exists, and
-- a start that failed before it delegated deletes its row. Rows count towards
-- the start rate for a minute after created_at, and towards the active-run
-- limit while their run's workflow is pending or active (an unbound row while
-- its start is still in flight). The admission prunes its org's rows that
-- count towards neither.
CREATE TABLE service_account_run_starts (
    id TEXT PRIMARY KEY,
    -- The key's org; NULL when the key names none (only the per-key limits
    -- apply to it then).
    org_id TEXT CHECK (org_id <> ''),
    -- The access token's id (accesstoken.Principal.TokenID): the key.
    token_id TEXT NOT NULL CHECK (token_id <> ''),
    -- The run (workflows.id) the start made; NULL until it is known.
    run_id TEXT,
    created_at TIMESTAMPTZ NOT NULL
);
COMMENT ON TABLE service_account_run_starts IS 'forge:no-entity';
CREATE INDEX service_account_run_starts_org ON service_account_run_starts (org_id, created_at);
CREATE INDEX service_account_run_starts_token ON service_account_run_starts (token_id, created_at);

-- An org's overrides of the deployment's run-start limits for its
-- service-account keys. NULL in a column keeps that limit's default (the API
-- server's config); a row with every column NULL is the same as no row.
CREATE TABLE org_run_limits (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    -- Runs one key may start per minute.
    key_starts_per_minute INTEGER CHECK (key_starts_per_minute > 0),
    -- Runs one key may have pending or active at once.
    key_max_active_runs INTEGER CHECK (key_max_active_runs > 0),
    -- Runs the org's keys together may start per minute.
    org_starts_per_minute INTEGER CHECK (org_starts_per_minute > 0),
    -- Runs the org's keys together may have pending or active at once.
    org_max_active_runs INTEGER CHECK (org_max_active_runs > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
COMMENT ON TABLE org_run_limits IS 'forge:no-entity';
