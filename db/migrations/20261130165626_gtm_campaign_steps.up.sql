-- forge:backward-compatible — two new tables, and on gtm_campaigns three NOT NULL columns whose constant default ('') is a catalog-only change plus one nullable column, with two CHECKs every existing row meets at those defaults; the previous release never names any of them, its inserts get the defaults, and its reads select named columns.

-- Migration: gtm_campaign_steps
-- Created: 2026-11-30T16:56:26Z
--
-- A campaign's plan as a checklist (GtmService ListCampaignSteps and the
-- rest, proto/reliant/v1/gtm_steps.proto), the templates a checklist is
-- made from, and the campaign's agent direction.
--
--   gtm_campaign_templates  an org's campaign templates: a key, a name and
--                           the steps a campaign made from it starts with.
--                           Runtime data: the service seeds the defaults
--                           (outreach, blog-post) per org on first use, from
--                           Go constants (orgs live in control-plane, so no
--                           migration can), and a person edits them.
--   gtm_campaign_steps      a campaign's steps, in position order, each
--                           TODO, DOING, DONE or SKIPPED. Progress counters
--                           ("3/12 sent") are derived from the campaign's
--                           items when read, never stored.
--   gtm_campaigns.direction_md (+ direction_updated_by, _by_kind, _at)
--                           what the campaign's agents are told to do now:
--                           read by every linked workflow, so editing it
--                           changes the next run with no workflow edit; who
--                           last changed it, and when.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign key
-- on (org_id, <link>), so a step can only belong to a campaign of its own
-- org; enum columns store the GtmService enum value NAMES; revision is the
-- optimistic-concurrency counter (1 on insert, UPDATE … WHERE revision =
-- $expected sets revision + 1).
--
-- The tables are new and empty, so their indexes and constraints are built
-- here, in the transaction that creates them. The gtm_campaigns columns have
-- constant defaults (or none), so adding them is a catalog update; their two
-- CHECKs read only the new columns, which every existing row holds at their
-- defaults ('' and NULL), so validating them cannot fail, and gtm_campaigns
-- is small (GTM is allowlisted orgs only), so the scan under the ACCESS
-- EXCLUSIVE lock is short. direction_md's length bound is the service's.
-- lock_timeout bounds the wait behind a long transaction, and the next
-- deploy retries.
--
-- Post-deploy verification (prod): the tables exist and are empty, and the
-- columns are there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm campaign steps" \
--     "SELECT (SELECT count(*) FROM gtm_campaign_templates), (SELECT count(*) FROM gtm_campaign_steps), (SELECT count(*) FROM gtm_campaigns WHERE direction_md <> '')"
--
-- Rollback: none needed. The previous release never names these tables or
-- the columns; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

-- direction_updated_* say who last changed direction_md and when: the
-- direction steers every linked workflow's next run, so a change to it is
-- attributable. An agent may change it only while the campaign is DRAFT
-- (the service's rule); kind is a GtmActorKind value name, '' until the
-- first change.
ALTER TABLE gtm_campaigns
    ADD COLUMN direction_md TEXT NOT NULL DEFAULT '',
    ADD COLUMN direction_updated_by TEXT NOT NULL DEFAULT '',
    ADD COLUMN direction_updated_by_kind TEXT NOT NULL DEFAULT '',
    ADD COLUMN direction_updated_at TIMESTAMPTZ,
    -- The kind is a GtmActorKind value name, or '' before the first change;
    -- a change is stamped whole (kind and time together).
    ADD CONSTRAINT gtm_campaigns_direction_updated_by_kind_known
        CHECK (direction_updated_by_kind IN ('', 'GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    ADD CONSTRAINT gtm_campaigns_direction_updated_stamped
        CHECK ((direction_updated_at IS NULL) = (direction_updated_by_kind = ''));
COMMENT ON COLUMN gtm_campaigns.direction_md IS
    'The agent direction (markdown) every workflow linked to the campaign reads before it acts; empty for none.';
COMMENT ON COLUMN gtm_campaigns.direction_updated_by IS
    'The user who last changed direction_md (for an agent, the user it acted for); empty until it changes.';
COMMENT ON COLUMN gtm_campaigns.direction_updated_by_kind IS
    'GTM_ACTOR_KIND_PERSON or GTM_ACTOR_KIND_AGENT: who last changed direction_md; empty until it changes.';
COMMENT ON COLUMN gtm_campaigns.direction_updated_at IS
    'When direction_md last changed; NULL until it does.';

-- A campaign template: the steps a campaign made from it starts with, and
-- the formats it plans by default. steps is a JSON array of
-- {title, description_md, kind} objects (kind a GtmCampaignStepKind value
-- name, never UNSPECIFIED), 1 to 50 of them. A SEED row was written by the
-- service's first-use seed (created_by empty); a person may edit it like any
-- other.
CREATE TABLE gtm_campaign_templates (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    key TEXT NOT NULL CONSTRAINT gtm_campaign_templates_key_slug CHECK (key ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    name TEXT NOT NULL CHECK (btrim(name) <> ''),
    description_md TEXT NOT NULL DEFAULT '',
    -- Every element is an object with string title and kind (and, when
    -- present, a string description_md), kind one of the step kinds. The
    -- lax path unwraps a nested array, so the strict type check beside it is
    -- what refuses [[{...}]].
    steps JSONB NOT NULL
        CONSTRAINT gtm_campaign_templates_steps_array CHECK (jsonb_typeof(steps) = 'array' AND jsonb_array_length(steps) BETWEEN 1 AND 50)
        CONSTRAINT gtm_campaign_templates_steps_shape CHECK (
            NOT jsonb_path_exists(steps, '$[*] ? (@.type() != "object" || !exists(@.title) || !exists(@.kind) || @.title.type() != "string" || @.kind.type() != "string" || (exists(@.description_md) && @.description_md.type() != "string") || !(@.kind like_regex "^GTM_CAMPAIGN_STEP_KIND_(FIND|RESEARCH|DRAFT|APPROVE|SEND|FOLLOW_UP|TRACK|CRM|PUBLISH|LEARN|CUSTOM)$"))')
            AND jsonb_path_query_array(steps, 'strict $[*].type()', '{}', true) <@ '["object"]'),
    default_formats TEXT[] NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_campaign_templates_default_formats_known CHECK (default_formats <@ ARRAY['GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER']::TEXT[]),
    source TEXT NOT NULL DEFAULT 'GTM_CAMPAIGN_TEMPLATE_SOURCE_PERSON'
        CHECK (source IN ('GTM_CAMPAIGN_TEMPLATE_SOURCE_SEED', 'GTM_CAMPAIGN_TEMPLATE_SOURCE_PERSON')),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    -- Who added it (empty for a seeded one) and who last changed it (empty
    -- until a person does).
    created_by TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_campaign_templates_creator CHECK ((source = 'GTM_CAMPAIGN_TEMPLATE_SOURCE_SEED') = (created_by = '')),
    -- The seed's ON CONFLICT target: an org holds each key once.
    CONSTRAINT gtm_campaign_templates_org_id_key_key UNIQUE (org_id, key),
    CONSTRAINT gtm_campaign_templates_org_id_id_key UNIQUE (org_id, id)
);

-- A campaign's step: one line of its checklist. DONE carries who marked it
-- and when; note is the last word on its status ("12 of 40 researched; the
-- rest next run"). Deleting the campaign deletes its steps.
CREATE TABLE gtm_campaign_steps (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    campaign_id TEXT NOT NULL,
    -- 1-based order in the campaign. Unique per campaign, checked at commit,
    -- so a reorder can move every step in one transaction.
    position INTEGER NOT NULL CHECK (position > 0),
    title TEXT NOT NULL CHECK (btrim(title) <> ''),
    description_md TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'GTM_CAMPAIGN_STEP_KIND_CUSTOM'
        CHECK (kind IN ('GTM_CAMPAIGN_STEP_KIND_FIND', 'GTM_CAMPAIGN_STEP_KIND_RESEARCH', 'GTM_CAMPAIGN_STEP_KIND_DRAFT', 'GTM_CAMPAIGN_STEP_KIND_APPROVE', 'GTM_CAMPAIGN_STEP_KIND_SEND', 'GTM_CAMPAIGN_STEP_KIND_FOLLOW_UP', 'GTM_CAMPAIGN_STEP_KIND_TRACK', 'GTM_CAMPAIGN_STEP_KIND_CRM', 'GTM_CAMPAIGN_STEP_KIND_PUBLISH', 'GTM_CAMPAIGN_STEP_KIND_LEARN', 'GTM_CAMPAIGN_STEP_KIND_CUSTOM')),
    status TEXT NOT NULL DEFAULT 'GTM_CAMPAIGN_STEP_STATUS_TODO'
        CHECK (status IN ('GTM_CAMPAIGN_STEP_STATUS_TODO', 'GTM_CAMPAIGN_STEP_STATUS_DOING', 'GTM_CAMPAIGN_STEP_STATUS_DONE', 'GTM_CAMPAIGN_STEP_STATUS_SKIPPED')),
    note TEXT NOT NULL DEFAULT '',
    done_by TEXT NOT NULL DEFAULT '',
    done_at TIMESTAMPTZ,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_campaign_steps_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE CASCADE,
    -- A DONE step says who and when; any other carries neither.
    CONSTRAINT gtm_campaign_steps_done_has_record CHECK (CASE
        WHEN status = 'GTM_CAMPAIGN_STEP_STATUS_DONE' THEN done_at IS NOT NULL AND done_by <> ''
        ELSE done_at IS NULL AND done_by = ''
    END),
    -- Also the (org_id, campaign_id) list's index, in position order.
    CONSTRAINT gtm_campaign_steps_org_id_campaign_id_position_key UNIQUE (org_id, campaign_id, position) DEFERRABLE INITIALLY DEFERRED,
    CONSTRAINT gtm_campaign_steps_org_id_id_key UNIQUE (org_id, id)
);
