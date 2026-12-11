-- forge:backward-compatible — two new tables only; the previous release never names them.

-- Migration: gtm_signals
-- Created: 2026-12-11T08:05:48Z
--
-- The GTM signal inbox (research/gtm/phase4/design-signal-inbox.md, §4,
-- decisions S1, S3, S5, S7, S8): people already asking, in public, for what
-- the org builds.
--
--   gtm_signal_monitors  what an org watches for: a name, a brief the scorer
--                        reads (what a good match is, in the org's words),
--                        per-source queries ({"hn": ["..."], "lobsters":
--                        [...], "stackexchange": [...]}, keys and sizes
--                        checked by the service), excluded words, the
--                        minimum score and an optional campaign. An agent
--                        creates PAUSED monitors only; a person makes one
--                        ACTIVE (a monitor is what a watcher fetches).
--   gtm_signals          one match: where it was posted, its title, a short
--                        excerpt, the scorer's score, fit and reason, and a
--                        drafted reply (talking points for Hacker News,
--                        whose guidelines ask for no generated text). Its
--                        lifecycle is a person's: NEW, then REPLIED (with
--                        the URL of their reply) or DISMISSED (with a
--                        reason). BELOW_THRESHOLD rows keep only the id, URL
--                        and score: they are the seen-state, so the scorer
--                        never ranks the same thing twice. Nothing here is
--                        ever posted.
--
-- Dedupe and seen-state are one unique index, (org_id, source,
-- external_id): a save is INSERT ... ON CONFLICT DO NOTHING, so a retried
-- run is idempotent and one item matching several monitors is one row (the
-- first monitor to find it is recorded).
--
-- Retention (S5) is a service sweep: BELOW_THRESHOLD rows are deleted after
-- 21 days, DISMISSED rows lose their excerpt, author and draft after 30
-- days, and NEW rows older than 30 days are dismissed as "expired".
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign
-- key on (org_id, <link>), so a row only links rows of its own org, and a
-- nullable link's ON DELETE SET NULL names its column (PostgreSQL 15+), so
-- org_id is never nulled; enum columns store the GtmService enum value
-- NAMES; revision is the optimistic-concurrency counter. The author and
-- excerpt are a stranger's words and handle: kept from the read-only role.
--
-- The tables are new and empty, so their indexes are built here, in the
-- transaction that creates them.
--
-- Post-deploy verification (prod): both tables exist and are empty until
-- the signal rpcs ship:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm signals" \
--     "SELECT (SELECT count(*) FROM gtm_signal_monitors), (SELECT count(*) FROM gtm_signals)"
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE gtm_signal_monitors (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 200),
    -- What a match is, in the org's words: the scorer reads it.
    brief_md TEXT NOT NULL DEFAULT '' CHECK (length(brief_md) <= 4000),
    -- Per-source queries; the service checks the keys against the known
    -- sources and each list's size.
    queries JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(queries) = 'object'),
    exclude_terms TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(exclude_terms) <= 50),
    min_score REAL NOT NULL DEFAULT 0.6 CHECK (min_score BETWEEN 0 AND 1),
    campaign_id TEXT,
    status TEXT NOT NULL DEFAULT 'GTM_SIGNAL_MONITOR_STATUS_PAUSED'
        CONSTRAINT gtm_signal_monitors_status_known CHECK (status IN ('GTM_SIGNAL_MONITOR_STATUS_ACTIVE', 'GTM_SIGNAL_MONITOR_STATUS_PAUSED')),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_by_kind TEXT NOT NULL
        CONSTRAINT gtm_signal_monitors_created_by_kind_known CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    updated_by_kind TEXT NOT NULL
        CONSTRAINT gtm_signal_monitors_updated_by_kind_known CHECK (updated_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_signal_monitors_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE SET NULL (campaign_id),
    -- The target of the signals' same-org monitor link.
    CONSTRAINT gtm_signal_monitors_org_id_id_key UNIQUE (org_id, id)
);
CREATE INDEX gtm_signal_monitors_org_status_idx ON gtm_signal_monitors (org_id, status);
CREATE INDEX gtm_signal_monitors_org_campaign_idx ON gtm_signal_monitors (org_id, campaign_id) WHERE campaign_id IS NOT NULL;

CREATE TABLE gtm_signals (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    -- The monitor that found it; NULL for PRODUCT, MANUAL and INTEGRATION.
    monitor_id TEXT,
    -- INTEGRATION is a GitHub star, a Slack join or a webhook. Reddit is not
    -- read (its Developer Terms forbid a monetized product reading it
    -- without an agreement): a Reddit thread comes in by hand, MANUAL.
    source TEXT NOT NULL
        CONSTRAINT gtm_signals_source_known CHECK (source IN ('GTM_SIGNAL_SOURCE_HN', 'GTM_SIGNAL_SOURCE_LOBSTERS',
            'GTM_SIGNAL_SOURCE_STACKEXCHANGE', 'GTM_SIGNAL_SOURCE_EMAIL_ALERT', 'GTM_SIGNAL_SOURCE_MANUAL',
            'GTM_SIGNAL_SOURCE_PRODUCT', 'GTM_SIGNAL_SOURCE_INTEGRATION')),
    -- The item's id in its source: 'hn:4123', 'email:<sha256 of the url>'.
    external_id TEXT NOT NULL CHECK (external_id ~ '^[A-Za-z0-9:_.-]{1,200}$'),
    url TEXT NOT NULL DEFAULT '' CHECK (url = '' OR (url ~ '^https://' AND length(url) <= 2048)),
    -- story, comment, question; the event, for PRODUCT.
    kind TEXT NOT NULL DEFAULT '' CHECK (length(kind) <= 64),
    -- Where it was posted: 'Hacker News', 'lobste.rs/t/go'.
    where_label TEXT NOT NULL DEFAULT '' CHECK (length(where_label) <= 200),
    author TEXT NOT NULL DEFAULT '' CHECK (length(author) <= 200),
    title TEXT NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    excerpt TEXT NOT NULL DEFAULT '' CHECK (length(excerpt) <= 600),
    posted_at TIMESTAMPTZ,
    -- The scorer's relevance (0 to 1), its fit judgment and why.
    score REAL CHECK (score BETWEEN 0 AND 1),
    fit BOOLEAN NOT NULL DEFAULT false,
    why TEXT NOT NULL DEFAULT '' CHECK (length(why) <= 400),
    -- The drafted reply, which a person posts by hand if at all: prose, or
    -- talking points (always, for Hacker News).
    draft_md TEXT NOT NULL DEFAULT '' CHECK (length(draft_md) <= 2000),
    draft_kind TEXT NOT NULL DEFAULT 'GTM_SIGNAL_DRAFT_KIND_REPLY'
        CONSTRAINT gtm_signals_draft_kind_known CHECK (draft_kind IN ('GTM_SIGNAL_DRAFT_KIND_REPLY', 'GTM_SIGNAL_DRAFT_KIND_TALKING_POINTS')),
    status TEXT NOT NULL DEFAULT 'GTM_SIGNAL_STATUS_NEW'
        CONSTRAINT gtm_signals_status_known CHECK (status IN ('GTM_SIGNAL_STATUS_NEW',
            'GTM_SIGNAL_STATUS_REPLIED', 'GTM_SIGNAL_STATUS_DISMISSED', 'GTM_SIGNAL_STATUS_BELOW_THRESHOLD')),
    -- A person's record: the URL of the reply they posted, who decided and
    -- when, and why they dismissed it.
    replied_url TEXT CHECK (replied_url ~ '^https://' AND length(replied_url) <= 2048),
    decided_by TEXT NOT NULL DEFAULT '',
    decided_at TIMESTAMPTZ,
    dismiss_reason TEXT NOT NULL DEFAULT '' CHECK (length(dismiss_reason) <= 500),
    -- Saved as a prospect; a post planned from it.
    contact_id TEXT,
    item_id TEXT,
    -- The run that found it: a reference, not a foreign key.
    run_id TEXT NOT NULL DEFAULT '' CHECK (length(run_id) <= 200),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_by_kind TEXT NOT NULL
        CONSTRAINT gtm_signals_created_by_kind_known CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    -- When a digest (the Inbox notice, or Slack) first listed it; NULL until
    -- then, so a failed digest is retried by the next run.
    digested_at TIMESTAMPTZ,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_signals_replied_has_url CHECK (status <> 'GTM_SIGNAL_STATUS_REPLIED' OR replied_url IS NOT NULL),
    CONSTRAINT gtm_signals_monitor_same_org_fkey FOREIGN KEY (org_id, monitor_id)
        REFERENCES gtm_signal_monitors (org_id, id) ON DELETE SET NULL (monitor_id),
    CONSTRAINT gtm_signals_contact_same_org_fkey FOREIGN KEY (org_id, contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE SET NULL (contact_id),
    CONSTRAINT gtm_signals_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE SET NULL (item_id),
    CONSTRAINT gtm_signals_org_id_id_key UNIQUE (org_id, id)
);
COMMENT ON COLUMN gtm_signals.author IS 'forge:secret';
COMMENT ON COLUMN gtm_signals.excerpt IS 'forge:secret';
-- The dedupe and the seen-state.
CREATE UNIQUE INDEX gtm_signals_org_source_external_key ON gtm_signals (org_id, source, external_id);
-- The inbox: by status, best first.
CREATE INDEX gtm_signals_org_status_score_idx ON gtm_signals (org_id, status, score DESC, created_at DESC);
-- The retention sweep, and the digest's not-yet-listed rows.
CREATE INDEX gtm_signals_org_status_created_idx ON gtm_signals (org_id, status, created_at);
-- The links' ON DELETE SET NULL.
CREATE INDEX gtm_signals_org_monitor_idx ON gtm_signals (org_id, monitor_id) WHERE monitor_id IS NOT NULL;
CREATE INDEX gtm_signals_org_contact_idx ON gtm_signals (org_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX gtm_signals_org_item_idx ON gtm_signals (org_id, item_id) WHERE item_id IS NOT NULL;
