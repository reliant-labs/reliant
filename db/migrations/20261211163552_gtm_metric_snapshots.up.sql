-- forge:backward-compatible — one new table; the previous release never names it.

-- Migration: gtm_metric_snapshots
-- Created: 2026-12-11T07:10:39Z
--
-- Manual metric snapshots (research/gtm/phase4/design-repo-free-gtm.md §2.10,
-- G10): the value of one of an org's metrics (MAU, signups, churn, revenue,
-- pipeline: a free-form key) for one period, recorded by a person or by an
-- agent, for orgs whose product does not send product events to Reliant
-- observability. The growth-review and investor-update templates read them
-- when read_product_analytics has no answer, and say where each number came
-- from.
--
-- Provenance follows the claims registry (gtm_claims): a person's record is
-- VERIFIED with its verifier and time; an agent's is UNVERIFIED and carries
-- its source (a pasted export, a dashboard, a report) until a person
-- verifies it. Only a person verifies or retires one; an agent edits only an
-- UNVERIFIED row an agent recorded. RETIRED keeps a wrong number's history
-- and frees its period for a new record: an org holds one live (not retired)
-- value per metric and period.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane), enum value NAMES stored as text
-- (GtmMetricSnapshotStatus, GtmActorKind), revision for optimistic writes.
--
-- Post-deploy verification (prod): the table exists:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_metric_snapshots" "SELECT count(*) FROM gtm_metric_snapshots"
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE gtm_metric_snapshots (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    -- The metric, a lower-case key the org chooses: mau, signups, churn_pct,
    -- revenue_usd, pipeline_usd.
    metric_key TEXT NOT NULL CHECK (metric_key ~ '^[a-z][a-z0-9_]{0,63}$'),
    -- The period the value covers, both days included.
    period_start DATE NOT NULL,
    period_end DATE NOT NULL,
    value DOUBLE PRECISION NOT NULL
        CONSTRAINT gtm_metric_snapshots_value_finite CHECK (value <> 'NaN' AND value > '-Infinity' AND value < 'Infinity'),
    -- What the value counts: users, USD, %. Empty for a plain count.
    unit TEXT NOT NULL DEFAULT '' CHECK (length(unit) <= 32),
    -- Where the number comes from (a dashboard, an export, a report). An
    -- agent's record always has one.
    source TEXT NOT NULL DEFAULT '' CHECK (length(source) <= 2000),
    notes TEXT NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
    status TEXT NOT NULL DEFAULT 'GTM_METRIC_SNAPSHOT_STATUS_UNVERIFIED'
        CHECK (status IN ('GTM_METRIC_SNAPSHOT_STATUS_VERIFIED', 'GTM_METRIC_SNAPSHOT_STATUS_UNVERIFIED',
            'GTM_METRIC_SNAPSHOT_STATUS_RETIRED')),
    -- Who recorded it (the person, or the person an agent acted for), how,
    -- and from which agent chat.
    recorded_by TEXT NOT NULL CHECK (recorded_by <> ''),
    recorded_by_kind TEXT NOT NULL
        CONSTRAINT gtm_metric_snapshots_recorded_by_kind_known CHECK (recorded_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    recorded_chat_id TEXT NOT NULL DEFAULT '',
    verified_by TEXT NOT NULL DEFAULT '',
    verified_at TIMESTAMPTZ,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_metric_snapshots_period_order CHECK (period_end >= period_start),
    CONSTRAINT gtm_metric_snapshots_verified_has_verifier CHECK (
        status <> 'GTM_METRIC_SNAPSHOT_STATUS_VERIFIED' OR (verified_by <> '' AND verified_at IS NOT NULL)),
    CONSTRAINT gtm_metric_snapshots_agent_has_source CHECK (
        recorded_by_kind <> 'GTM_ACTOR_KIND_AGENT' OR btrim(source) <> '')
);
-- Fixed at creation: a different metric or period is a different record.
COMMENT ON COLUMN gtm_metric_snapshots.metric_key IS 'forge:immutable';
COMMENT ON COLUMN gtm_metric_snapshots.period_start IS 'forge:immutable';
COMMENT ON COLUMN gtm_metric_snapshots.period_end IS 'forge:immutable';
-- One live value per metric and period.
CREATE UNIQUE INDEX gtm_metric_snapshots_one_live_idx ON gtm_metric_snapshots (org_id, metric_key, period_start, period_end)
    WHERE status <> 'GTM_METRIC_SNAPSHOT_STATUS_RETIRED';
CREATE INDEX gtm_metric_snapshots_org_period_idx ON gtm_metric_snapshots (org_id, period_end DESC, metric_key);
