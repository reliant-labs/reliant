-- forge:backward-compatible — new tables only; older releases never read them

-- Migration: gtm_ads
-- Created: 2026-12-17T09:53:29Z
--
-- GTM ads (research/gtm/phase4/design-mcp-approval-and-ads.md §3): an ad is
-- an AD item (gtm_items, format GTM_ITEM_FORMAT_AD) plus the platform spec
-- stored here. Every call to the ad platform (through the org's Cogny
-- connection) is a person's press on a card bound to the exact calls by a
-- hash, and is recorded in gtm_ad_actions before it is made.
--
--   gtm_ad_specs    one per AD item: the platform, account and connection,
--                   the exact create call (and Reddit's budget call), the
--                   budget caps and dates, and where the campaign stands.
--   gtm_ad_actions  one per press (and per armed pause): the calls, their
--                   hash, who decided, and what the platform answered.
--   gtm_ad_results  one per (ad, day): aggregates the ads-results sync read.
--   gtm_ad_caps     one per org: no ad may cap its budget above these.
--
-- Amounts are minor units of the spec's currency (cents for USD). Enum-like
-- columns store the proto value's name (gtm_ads.proto).
--
-- Tenancy: org_id has no foreign key (orgs live in control-plane); item,
-- campaign and ad links are composite (org_id, id) foreign keys, so a row only
-- names its own org's rows.
--
-- Post-deploy verification (prod): the tables exist:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_ads" "SELECT count(*) FROM gtm_ad_specs"
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE gtm_ad_specs (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    item_id TEXT NOT NULL CHECK (item_id <> ''),
    campaign_id TEXT,
    platform TEXT NOT NULL CHECK (platform IN (
        'GTM_AD_PLATFORM_GOOGLE_ADS', 'GTM_AD_PLATFORM_META_ADS', 'GTM_AD_PLATFORM_OPENAI_ADS',
        'GTM_AD_PLATFORM_X_ADS', 'GTM_AD_PLATFORM_LINKEDIN_ADS', 'GTM_AD_PLATFORM_REDDIT_ADS')),
    account_id TEXT NOT NULL CHECK (account_id <> '' AND length(account_id) <= 128),
    -- The org's Cogny connection (connections.id); no foreign key, as for
    -- every connection reference in GTM.
    connection_id TEXT NOT NULL CHECK (connection_id <> ''),
    -- The Cogny action ids (cogny/<create_action>@1) and their arguments, as
    -- validated and stored: the create's status field always says paused.
    create_action TEXT NOT NULL CHECK (create_action <> ''),
    create_args JSONB NOT NULL CHECK (jsonb_typeof(create_args) = 'object'),
    budget_action TEXT NOT NULL DEFAULT '',
    budget_args JSONB CHECK (budget_args IS NULL OR jsonb_typeof(budget_args) = 'object'),
    currency TEXT NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    daily_cap_minor BIGINT NOT NULL CHECK (daily_cap_minor > 0),
    lifetime_cap_minor BIGINT NOT NULL CHECK (lifetime_cap_minor >= daily_cap_minor),
    starts_on DATE,
    ends_on DATE CHECK (ends_on IS NULL OR starts_on IS NULL OR ends_on >= starts_on),
    final_url TEXT NOT NULL DEFAULT '' CHECK (length(final_url) <= 2048),
    status TEXT NOT NULL CHECK (status IN (
        'GTM_AD_STATUS_DRAFT', 'GTM_AD_STATUS_CREATING', 'GTM_AD_STATUS_PAUSED', 'GTM_AD_STATUS_UPDATING',
        'GTM_AD_STATUS_ACTIVE', 'GTM_AD_STATUS_ENDED', 'GTM_AD_STATUS_FAILED')),
    platform_campaign_id TEXT NOT NULL DEFAULT '' CHECK (length(platform_campaign_id) <= 256),
    -- The pause Activate pre-approved (design D5): its hash binds the pause
    -- call to this campaign; spent once (auto_pause_used_at).
    auto_pause_hash TEXT NOT NULL DEFAULT '',
    auto_pause_used_at TIMESTAMPTZ,
    -- Why the last call failed or could not be confirmed: Reliant's sentence,
    -- never a credential.
    last_error TEXT NOT NULL DEFAULT '' CHECK (length(last_error) <= 2000),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    activated_by TEXT NOT NULL DEFAULT '',
    activated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_ad_specs_item_id_key UNIQUE (item_id),
    CONSTRAINT gtm_ad_specs_org_id_id_key UNIQUE (org_id, id),
    CONSTRAINT gtm_ad_specs_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_ad_specs_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE SET NULL (campaign_id)
);
CREATE INDEX gtm_ad_specs_org_campaign_idx ON gtm_ad_specs (org_id, campaign_id);
CREATE INDEX gtm_ad_specs_org_status_idx ON gtm_ad_specs (org_id, status);

CREATE TABLE gtm_ad_actions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    ad_id TEXT NOT NULL CHECK (ad_id <> ''),
    kind TEXT NOT NULL CHECK (kind IN (
        'GTM_AD_PRESS_KIND_CREATE_PAUSED', 'GTM_AD_PRESS_KIND_ACTIVATE', 'GTM_AD_PRESS_KIND_PAUSE')),
    -- The calls made, in order: [{"action": ..., "arguments": {...}}].
    calls JSONB NOT NULL CHECK (jsonb_typeof(calls) = 'array'),
    args_hash TEXT NOT NULL CHECK (args_hash <> ''),
    -- The person who pressed; for an armed pause, the person whose Activate
    -- armed it (auto true).
    decided_by TEXT NOT NULL CHECK (decided_by <> ''),
    auto BOOLEAN NOT NULL DEFAULT false,
    decided_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- What the platform answered (cut to 16 KiB of text), and the error.
    result TEXT NOT NULL DEFAULT '' CHECK (length(result) <= 16384),
    error TEXT NOT NULL DEFAULT '' CHECK (length(error) <= 2000),
    finished_at TIMESTAMPTZ,
    -- An ACTIVATE's campaign budget and end date as the platform reported
    -- them before it started (0 / NULL: none): what bounds the spend of
    -- that run when a later Activate counts the runs before it.
    daily_minor BIGINT NOT NULL DEFAULT 0 CHECK (daily_minor >= 0),
    lifetime_minor BIGINT NOT NULL DEFAULT 0 CHECK (lifetime_minor >= 0),
    ends_on DATE,
    CONSTRAINT gtm_ad_actions_ad_same_org_fkey FOREIGN KEY (org_id, ad_id)
        REFERENCES gtm_ad_specs (org_id, id) ON DELETE CASCADE
);
CREATE INDEX gtm_ad_actions_ad_idx ON gtm_ad_actions (org_id, ad_id, decided_at);

CREATE TABLE gtm_ad_results (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    ad_id TEXT NOT NULL CHECK (ad_id <> ''),
    day DATE NOT NULL,
    spend_minor BIGINT NOT NULL DEFAULT 0 CHECK (spend_minor >= 0),
    currency TEXT NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    impressions BIGINT NOT NULL DEFAULT 0 CHECK (impressions >= 0),
    clicks BIGINT NOT NULL DEFAULT 0 CHECK (clicks >= 0),
    platform_conversions DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (platform_conversions >= 0),
    fetched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ad_id, day),
    CONSTRAINT gtm_ad_results_ad_same_org_fkey FOREIGN KEY (org_id, ad_id)
        REFERENCES gtm_ad_specs (org_id, id) ON DELETE CASCADE
);
CREATE INDEX gtm_ad_results_org_day_idx ON gtm_ad_results (org_id, day);

CREATE TABLE gtm_ad_caps (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    currency TEXT NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    max_daily_minor BIGINT NOT NULL CHECK (max_daily_minor >= 0),
    max_lifetime_minor BIGINT NOT NULL CHECK (max_lifetime_minor >= max_daily_minor),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON COLUMN gtm_ad_specs.auto_pause_hash IS 'forge:readable — a SHA-256 over the auto-pause call a person approved (action and argument hash), compared on the press; not a credential';
COMMENT ON COLUMN gtm_ad_actions.args_hash IS 'forge:readable — a SHA-256 over an ad action''s arguments, binding the recorded call to the press that approved it; not a credential';
