-- forge:backward-compatible — one new table; the previous release never names it.

-- Migration: gtm_work_attempts
-- Created: 2026-12-16T18:08:23Z
--
-- The GTM work ledger (research/gtm/phase5/design-workflow-state.md §3.2):
-- which subjects (a contact, an item) a GTM workflow has worked on, how many
-- times, and whether it may again. A run claims its subjects at pick time
-- (claim_gtm_work): the service skips one leased by another run, one BLOCKED,
-- or one not yet eligible again, and counts an attempt on the rest. The run
-- closes them however it ends (finish_gtm_work, in its finally): DONE, or
-- FAILED, which becomes BLOCKED once the attempts reach the run's limit. A
-- claim whose run died without closing it lapses at lease_until, and the next
-- claim counts it as a failed attempt. A person unblocks a subject
-- (ResetWorkAttempt), which deletes its row.
--
-- One row per (org, workflow key, subject): the key is the GTM workflow
-- template's key (teardown-outreach), so two workflows keep separate
-- ledgers on the same contact. subject_id names a row of the org's own
-- tables with no foreign key (the subject is a contact or an item);
-- deleting a contact deletes its rows (the service, in the delete's
-- transaction). last_error is the workflow's short reason, never a person's
-- data.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); enum columns store the GtmService
-- enum value NAMES. The table is new and empty, so its index is built here.
--
-- Post-deploy verification (prod): the table exists and is empty until a
-- workflow claims work:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm work ledger" \
--     "SELECT count(*) FROM gtm_work_attempts"
--
-- Rollback: none needed. The previous release never names the table.

CREATE TABLE gtm_work_attempts (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    workflow_key TEXT NOT NULL
        CONSTRAINT gtm_work_attempts_workflow_key_slug CHECK (workflow_key ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    subject_kind TEXT NOT NULL
        CONSTRAINT gtm_work_attempts_subject_kind_known CHECK (subject_kind IN ('GTM_WORK_SUBJECT_KIND_CONTACT', 'GTM_WORK_SUBJECT_KIND_ITEM')),
    subject_id TEXT NOT NULL CHECK (subject_id <> '' AND length(subject_id) <= 200),
    state TEXT NOT NULL
        CONSTRAINT gtm_work_attempts_state_known CHECK (state IN ('GTM_WORK_STATE_CLAIMED', 'GTM_WORK_STATE_DONE', 'GTM_WORK_STATE_FAILED', 'GTM_WORK_STATE_BLOCKED')),
    -- Attempts since the subject was last DONE (a DONE resets it to 0).
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    -- While CLAIMED: until when the claiming run holds it.
    lease_until TIMESTAMPTZ,
    -- Not claimable before this (a retry delay after DONE or FAILED).
    next_eligible_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
    -- The run that last claimed or closed it.
    last_run_id TEXT NOT NULL DEFAULT '' CHECK (length(last_run_id) <= 200),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, workflow_key, subject_kind, subject_id),
    CONSTRAINT gtm_work_attempts_claimed_leased CHECK (state <> 'GTM_WORK_STATE_CLAIMED' OR lease_until IS NOT NULL)
);
-- A subject's rows across workflows: the prospect page, and a contact's delete.
CREATE INDEX gtm_work_attempts_subject_idx ON gtm_work_attempts (org_id, subject_kind, subject_id);
