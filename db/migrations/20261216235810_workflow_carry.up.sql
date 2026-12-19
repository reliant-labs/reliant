-- forge:backward-compatible — two new tables; the previous release never names them.

-- Migration: workflow_carry
-- Created: 2026-12-16T23:58:12Z
--
-- Activation carry (Workflow.carry; research design
-- design-workflow-state.md §3.1): what a workflow's runs remember from one
-- run of an activation (a trigger) to the next.
--
--   workflow_carries      the current carry of an activation: the values its
--                         last run saved, under a revision every save
--                         compares and sets (a run saves only at the
--                         revision it read, so an overlapping run's save is
--                         refused, never merged). key is 'carry' for now: the
--                         one carry of the activation; a keyed store later
--                         adds keys without a breaking change. A person's
--                         Reset empties it at revision + 1 (reset_by,
--                         reset_at), audited in trigger_changes. The row goes
--                         with its trigger (ON DELETE CASCADE) and is never
--                         pruned.
--   workflow_carry_runs   one row per run that ended with carry: what it read
--                         and what it saved, or why it did not (conflict, a
--                         template error, over the cap). For the run page and
--                         history; it goes with the run's row (run retention).
--
-- Values are what the workflow's author declared: ids, cursors, counters and
-- decisions (the service caps them at 50 keys and 64 KiB), never personal
-- data or prose, which belong in a domain table that suppression and deletion
-- reach. Both tables are new and empty, so their indexes are built here.
--
-- Post-deploy verification (prod): both tables exist and are empty until a
-- workflow declares carry:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify workflow carry" \
--     "SELECT (SELECT count(*) FROM workflow_carries), (SELECT count(*) FROM workflow_carry_runs)"
--
-- Rollback: none needed. The previous release never names these tables, and
-- it refuses a workflow that declares carry: with its unknown-field error.

CREATE TABLE workflow_carries (
    trigger_id TEXT NOT NULL REFERENCES triggers (id) ON DELETE CASCADE,
    key TEXT NOT NULL DEFAULT 'carry' CONSTRAINT workflow_carries_key_known CHECK (key = 'carry'),
    revision BIGINT NOT NULL CHECK (revision > 0),
    value JSONB NOT NULL DEFAULT '{}' CONSTRAINT workflow_carries_value_object CHECK (jsonb_typeof(value) = 'object'),
    carry_version TEXT NOT NULL DEFAULT '' CHECK (length(carry_version) <= 64),
    -- The run that saved it and how it ended; '' after a reset.
    run_id TEXT NOT NULL DEFAULT '' CHECK (length(run_id) <= 200),
    run_status TEXT NOT NULL DEFAULT '' CHECK (run_status IN ('', 'completed', 'failed', 'cancelled')),
    finished_at TIMESTAMPTZ,
    -- A person's reset: who and when.
    reset_by TEXT NOT NULL DEFAULT '' CHECK (length(reset_by) <= 200),
    reset_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (trigger_id, key)
);

CREATE TABLE workflow_carry_runs (
    run_id TEXT PRIMARY KEY REFERENCES workflows (id) ON DELETE CASCADE,
    trigger_id TEXT NOT NULL CHECK (trigger_id <> ''),
    carry_in JSONB CONSTRAINT workflow_carry_runs_in_object CHECK (carry_in IS NULL OR jsonb_typeof(carry_in) = 'object'),
    revision_in BIGINT NOT NULL DEFAULT 0 CHECK (revision_in >= 0),
    carry_out JSONB CONSTRAINT workflow_carry_runs_out_object CHECK (carry_out IS NULL OR jsonb_typeof(carry_out) = 'object'),
    revision_out BIGINT NOT NULL DEFAULT 0 CHECK (revision_out >= 0),
    outcome TEXT NOT NULL CONSTRAINT workflow_carry_runs_outcome_known CHECK (outcome IN ('saved', 'unchanged', 'conflict', 'error')),
    note TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- An activation's runs, newest first.
CREATE INDEX workflow_carry_runs_trigger_idx ON workflow_carry_runs (trigger_id, created_at DESC);
-- Read and written through internal/store/workflow_carry_repo_ext.go only.
COMMENT ON TABLE workflow_carries IS 'forge:no-entity';
COMMENT ON TABLE workflow_carry_runs IS 'forge:no-entity';
