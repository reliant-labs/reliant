-- forge:backward-compatible — new tables only; nothing existing is read or changed

-- Migration: gtm_auto_approve
-- Created: 2026-12-01T08:55:07Z
--
-- GTM auto-approve rules (GtmService approvals settings): an org's own
-- rules that let an approved-by-rule email go out without an approval card,
-- or move a non-email item from REVIEW to APPROVED, under guardrails the
-- service enforces (internal/gtm/auto.go). Every rule is off by default, set
-- by a person, and covers items only: there is no rule kind for claims
-- (facts) or strategies, and the kind CHECK below admits none.
--
-- Tenancy as in create_gtm: every row carries org_id, no foreign key to the
-- org (it lives in control-plane). Enum columns store the GtmService enum
-- value names; the proto zero is never stored.
--
-- Post-deploy verification (prod): the five tables exist and are empty:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm auto-approve tables" \
--     "SELECT (SELECT count(*) FROM gtm_auto_settings), (SELECT count(*) FROM gtm_auto_rules), (SELECT count(*) FROM gtm_suppressions), (SELECT count(*) FROM gtm_auto_actions), (SELECT count(*) FROM gtm_auto_send_grants)"
--
-- Rollback: none needed. The previous release never names these tables.

-- The org's kill switch and its auto-send caps. paused stops every auto rule
-- at once, checked at the moment of action. hourly_cap and daily_cap bound
-- the org's auto-sends per rolling hour and day, across every rule (a rule
-- may set a lower limit of its own; the count is always org-wide). No row
-- means not paused, 5 an hour and 20 a day.
--
-- Cap atomicity: every auto-send's claim runs in a SERIALIZABLE transaction
-- (retried on a serialization failure) that locks this row (SELECT … FOR
-- UPDATE), counts the org's sends in gtm_auto_actions and writes its own
-- PENDING row. The lock and SERIALIZABLE together keep concurrent sends from
-- passing the caps; the isolation level must NOT be lowered.
CREATE TABLE gtm_auto_settings (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    paused BOOLEAN NOT NULL DEFAULT false,
    hourly_cap INTEGER NOT NULL DEFAULT 5 CHECK (hourly_cap BETWEEN 1 AND 1000),
    daily_cap INTEGER NOT NULL DEFAULT 20 CHECK (daily_cap BETWEEN 1 AND 10000),
    updated_by TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_auto_settings_caps_ordered CHECK (hourly_cap <= daily_cap)
);

-- An auto rule. EMAIL_SEND sends an email-type item without a card when its
-- campaign, format and every recipient are in scope, under the org's caps
-- (and the rule's own lower ones, when set; 0 is none), from the Gmail
-- account it is bound to. ITEM_APPROVE approves a non-email item that
-- reaches REVIEW. updated_by, who set the rule's current revision (every
-- edit sets it), is the approver of record of what it does; created_by is
-- kept.
CREATE TABLE gtm_auto_rules (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 200),
    kind TEXT NOT NULL
        CONSTRAINT gtm_auto_rules_kind_known CHECK (kind IN ('GTM_AUTO_RULE_KIND_EMAIL_SEND', 'GTM_AUTO_RULE_KIND_ITEM_APPROVE')),
    enabled BOOLEAN NOT NULL DEFAULT false,
    all_campaigns BOOLEAN NOT NULL DEFAULT false,
    campaign_ids TEXT[] NOT NULL DEFAULT '{}',
    formats TEXT[] NOT NULL DEFAULT '{}',
    allow_any_recipient BOOLEAN NOT NULL DEFAULT false,
    allowed_domains TEXT[] NOT NULL DEFAULT '{}',
    allowed_addresses TEXT[] NOT NULL DEFAULT '{}',
    hourly_cap INTEGER NOT NULL DEFAULT 0 CHECK (hourly_cap BETWEEN 0 AND 1000),
    daily_cap INTEGER NOT NULL DEFAULT 0 CHECK (daily_cap BETWEEN 0 AND 10000),
    connection_id TEXT NOT NULL DEFAULT '',
    sender_address TEXT NOT NULL DEFAULT '',
    -- "Send drafts without item review": an EMAIL_SEND rule also covers an
    -- email still in REVIEW (approving it as it sends). Off: only an
    -- APPROVED email is covered.
    send_from_review BOOLEAN NOT NULL DEFAULT false,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_auto_rules_has_scope CHECK (all_campaigns OR cardinality(campaign_ids) > 0),
    CONSTRAINT gtm_auto_rules_has_formats CHECK (cardinality(formats) > 0),
    CONSTRAINT gtm_auto_rules_email_formats CHECK (
        kind <> 'GTM_AUTO_RULE_KIND_EMAIL_SEND'
        OR formats <@ ARRAY['GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH']::TEXT[]),
    CONSTRAINT gtm_auto_rules_approve_formats CHECK (
        kind <> 'GTM_AUTO_RULE_KIND_ITEM_APPROVE'
        OR formats <@ ARRAY['GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER']::TEXT[]),
    CONSTRAINT gtm_auto_rules_email_send_fields CHECK (
        kind <> 'GTM_AUTO_RULE_KIND_EMAIL_SEND'
        OR (connection_id <> '' AND sender_address <> ''
            AND (allow_any_recipient OR cardinality(allowed_domains) + cardinality(allowed_addresses) > 0))),
    CONSTRAINT gtm_auto_rules_approve_no_email_fields CHECK (
        kind <> 'GTM_AUTO_RULE_KIND_ITEM_APPROVE'
        OR (connection_id = '' AND sender_address = '' AND hourly_cap = 0 AND daily_cap = 0 AND NOT allow_any_recipient AND NOT send_from_review
            AND cardinality(allowed_domains) = 0 AND cardinality(allowed_addresses) = 0))
);
-- Recipient allowlists are third-party addresses: kept from the read-only role.
COMMENT ON COLUMN gtm_auto_rules.allowed_addresses IS 'forge:secret';
COMMENT ON COLUMN gtm_auto_rules.kind IS 'forge:immutable';
CREATE INDEX gtm_auto_rules_org_id_kind_idx ON gtm_auto_rules (org_id, kind);

-- The org's suppression (opt-out) list: a lower-cased address, or a bare
-- domain that suppresses every address at it. An auto-send to any of them is
-- refused.
CREATE TABLE gtm_suppressions (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    entry TEXT NOT NULL CHECK (entry <> '' AND entry = lower(entry)),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, entry)
);
COMMENT ON COLUMN gtm_suppressions.entry IS 'forge:secret';

-- The audit: one row per auto-approval or auto-send, with the rule (and its
-- revision and name, as they were), the person who set that revision as the
-- approver of record (approver_user_id) and the rule's creator,
-- the item and the content hash approved. An auto-send's row is written
-- PENDING in the transaction that claims the send (and counts the caps), and
-- settled SENT, NOT_SENT (nothing left; not counted against the caps) or
-- IN_DOUBT.
CREATE TABLE gtm_auto_actions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    rule_id TEXT NOT NULL CHECK (rule_id <> ''),
    rule_revision INTEGER NOT NULL CHECK (rule_revision > 0),
    rule_name TEXT NOT NULL,
    approver_user_id TEXT NOT NULL CHECK (approver_user_id <> ''),
    rule_created_by TEXT NOT NULL CHECK (rule_created_by <> ''),
    item_id TEXT NOT NULL CHECK (item_id <> ''),
    action TEXT NOT NULL
        CHECK (action IN ('GTM_AUTO_ACTION_KIND_APPROVE', 'GTM_AUTO_ACTION_KIND_SEND')),
    content_hash TEXT NOT NULL CHECK (content_hash <> ''),
    outcome TEXT NOT NULL
        CHECK (outcome IN ('GTM_AUTO_ACTION_OUTCOME_APPROVED', 'GTM_AUTO_ACTION_OUTCOME_PENDING', 'GTM_AUTO_ACTION_OUTCOME_SENT', 'GTM_AUTO_ACTION_OUTCOME_NOT_SENT', 'GTM_AUTO_ACTION_OUTCOME_IN_DOUBT')),
    gmail_message_id TEXT NOT NULL DEFAULT '',
    -- The rule's "send drafts without item review" toggle when it acted, and
    -- the item's status it acted from (REVIEW or APPROVED).
    send_from_review BOOLEAN NOT NULL DEFAULT false,
    from_status TEXT NOT NULL DEFAULT ''
        CHECK (from_status IN ('', 'GTM_ITEM_STATUS_REVIEW', 'GTM_ITEM_STATUS_APPROVED')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_auto_actions_outcome_fits CHECK (
        (action = 'GTM_AUTO_ACTION_KIND_APPROVE') = (outcome = 'GTM_AUTO_ACTION_OUTCOME_APPROVED'))
);
COMMENT ON COLUMN gtm_auto_actions.content_hash IS 'forge:readable SHA-256 of the approved content; a content hash, not a credential';
CREATE INDEX gtm_auto_actions_org_id_created_at_idx ON gtm_auto_actions (org_id, created_at DESC);
CREATE INDEX gtm_auto_actions_org_id_action_created_at_idx ON gtm_auto_actions (org_id, action, created_at);

-- What a rule evaluation bound for one send_gtm_email call: the rule and its
-- revision, the item and its revision, and the card hash (content and
-- sending account). Keyed by the runtime's run and tool call ids, never a
-- model value. The send re-checks all of it. A grant is good for 6 hours;
-- older ones are pruned (bounded, per org) whenever a grant is written.
CREATE TABLE gtm_auto_send_grants (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    run_id TEXT NOT NULL CHECK (run_id <> ''),
    tool_call_id TEXT NOT NULL CHECK (tool_call_id <> ''),
    item_id TEXT NOT NULL CHECK (item_id <> ''),
    item_revision INTEGER NOT NULL CHECK (item_revision > 0),
    rule_id TEXT NOT NULL CHECK (rule_id <> ''),
    rule_revision INTEGER NOT NULL CHECK (rule_revision > 0),
    card_hash TEXT NOT NULL CHECK (card_hash <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, run_id, tool_call_id)
);
COMMENT ON COLUMN gtm_auto_send_grants.card_hash IS 'forge:readable SHA-256 of the item content and sending account; a content hash, not a credential';
CREATE INDEX gtm_auto_send_grants_created_at_idx ON gtm_auto_send_grants (created_at);
