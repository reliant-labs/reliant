-- forge:backward-compatible — a new table; the previous release never reads it, and an org with no row has exactly the features the deployment's config gave it before.

-- Migration: org_feature_opt_ins
-- Created: 2026-12-11T03:40:38Z
--
-- An org admin's own switch for a self-serve feature (internal/orgfeatures):
-- one row per (org, feature) once an owner or admin of the org has turned it
-- on or off in Settings. Only GTM is self-serve today
-- (featuregate.SelfServe), and only on a deployment that sets
-- GTM_ALL_ORGS; elsewhere a row changes nothing (featuregate.NewOptIn is not
-- composed into the Gate).
--
--   * enabled: the switch. Turning it off keeps the row (false), so who
--     turned it off, and when, is still on record.
--   * updated_by: the user id of the admin who last flipped it.
--
-- Orgs live in the control plane, so org_id is not a foreign key, as on every
-- other org-keyed table here.
CREATE TABLE org_feature_opt_ins (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    feature TEXT NOT NULL CHECK (feature <> ''),
    enabled BOOLEAN NOT NULL DEFAULT false,
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT org_feature_opt_ins_pkey PRIMARY KEY (org_id, feature)
);
