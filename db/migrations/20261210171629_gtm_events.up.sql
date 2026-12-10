-- forge:backward-compatible — three new tables, and on gtm_org_settings nine new columns, each nullable with no default or NOT NULL with a constant one (a catalog change), with NOT VALID CHECKs (validated in 20261210171639_gtm_items_event_id_validate); the previous release never names any of them, its settings writes name their columns, and its inserts get the defaults.

-- Migration: gtm_events
-- Created: 2026-12-10T17:16:29Z
--
-- GTM events as first-class records (research/gtm/phase4/design-events.md,
-- §4, decision E1): conferences, meetups and other gatherings an org may go
-- to, speak at or sponsor, the people it met there, and the feeds its event
-- finder reads.
--
--   gtm_events          an event in the world: its days, place, cost, call
--                       for papers, where it sits against the org's
--                       location rule (placement), audience fit, and a
--                       person's lifecycle (SUGGESTED by the finder,
--                       CONSIDERING, REGISTERED, ATTENDED, FOLLOWED_UP, or
--                       SKIPPED with a reason). GTM never registers anyone,
--                       pays or submits a form: every status past SUGGESTED
--                       is a person's marker.
--   gtm_event_contacts  a contact met at (or speaking at, organizing,
--                       sponsoring) an event, a person's note about them,
--                       and the item that followed them up.
--   gtm_event_sources   the feeds the finder reads: confs.tech topic files
--                       (seeded) and iCal / RSS / JSON URLs a person adds
--                       (never an agent: a URL the finder fetches is an
--                       egress decision), with the finder's last read and
--                       error.
--   gtm_org_settings    gains the event preferences: the home area (a
--                       label, its cities, an optional centre and radius
--                       for feeds that carry coordinates, and its time
--                       zone), the rule for events elsewhere, the flagship
--                       list and the topics.
--
-- gtm_items.event_id (the event an item was drafted for) is added by
-- 20261210171632_gtm_items_event_id, its index by
-- 20261210171636_gtm_items_event_id_index.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign key
-- on (org_id, <link>), so a row only links rows of its own org, and a
-- nullable link's ON DELETE SET NULL names its column (PostgreSQL 15+), so
-- org_id is never nulled; enum columns store the GtmService enum value
-- NAMES; revision is the optimistic-concurrency counter.
--
-- Dedupe: one row per record in a source ((org_id, source_kind, source_ref)
-- when source_ref is set) and one per (name, first day) across sources
-- (name_norm is the lower-cased, whitespace-collapsed name, computed by the
-- database).
--
-- The new tables are empty, so their indexes and constraints are built here,
-- in the transaction that creates them. The settings columns' CHECKs are
-- added NOT VALID, so gtm_org_settings' ACCESS EXCLUSIVE lock is held for
-- the catalog change only; lock_timeout bounds the wait behind a long
-- transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the tables exist and are empty, and the
-- settings columns are there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm events" \
--     "SELECT (SELECT count(*) FROM gtm_events), (SELECT count(*) FROM gtm_event_contacts), (SELECT count(*) FROM gtm_event_sources), (SELECT count(*) FROM gtm_org_settings WHERE event_home_label <> '')"
--
-- Rollback: none needed. The previous release never names these tables or
-- columns; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

-- A feed the event finder reads. kind is how it is parsed; source is who
-- added it (SEED: the confs.tech topic files seeded from the org's topics,
-- created_by ''; PERSON: a person, with created_by). last_read_at and
-- last_error are the finder's last read of it ('' when it worked).
CREATE TABLE gtm_event_sources (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    kind TEXT NOT NULL
        CONSTRAINT gtm_event_sources_kind_known CHECK (kind IN ('GTM_EVENT_SOURCE_KIND_CONFS_TECH', 'GTM_EVENT_SOURCE_KIND_ICAL', 'GTM_EVENT_SOURCE_KIND_RSS')),
    url TEXT NOT NULL CONSTRAINT gtm_event_sources_url_https CHECK (url ~ '^https://' AND length(url) <= 2048),
    label TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    enabled BOOLEAN NOT NULL DEFAULT true,
    last_read_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
    -- How many events the last read parsed (0 before the first).
    last_count INTEGER NOT NULL DEFAULT 0 CHECK (last_count >= 0),
    source TEXT NOT NULL
        CONSTRAINT gtm_event_sources_source_known CHECK (source IN ('GTM_CHANNEL_SOURCE_SEED', 'GTM_CHANNEL_SOURCE_PERSON')),
    created_by TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_event_sources_creator CHECK ((source = 'GTM_CHANNEL_SOURCE_SEED') = (created_by = '')),
    CONSTRAINT gtm_event_sources_org_id_url_key UNIQUE (org_id, url),
    -- The target of gtm_events' same-org source link.
    CONSTRAINT gtm_event_sources_org_id_id_key UNIQUE (org_id, id)
);

-- An event. starts_on / ends_on are its own calendar days (its local dates);
-- starts_at / ends_at the instants when a feed gives them. Cost is minor
-- units in an ISO 4217 currency when known; cost_note says the rest ("free",
-- "$499 early bird until Jan 5"). size_note is attendance as the organizer
-- states it, with where it was read: never a fact for copy unless a person
-- adds it to the facts registry. placement_reason says why an event
-- elsewhere is high-value (required for HIGH_VALUE).
CREATE TABLE gtm_events (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 300),
    starts_on DATE NOT NULL,
    ends_on DATE NOT NULL,
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    online BOOLEAN NOT NULL DEFAULT false,
    city TEXT NOT NULL DEFAULT '' CHECK (length(city) <= 200),
    country TEXT NOT NULL DEFAULT '' CHECK (length(country) <= 100),
    venue TEXT NOT NULL DEFAULT '' CHECK (length(venue) <= 300),
    latitude DOUBLE PRECISION CHECK (latitude BETWEEN -90 AND 90),
    longitude DOUBLE PRECISION CHECK (longitude BETWEEN -180 AND 180),
    url TEXT NOT NULL DEFAULT '' CHECK (url = '' OR (url ~ '^https?://' AND length(url) <= 2048)),
    cost_minor BIGINT CHECK (cost_minor >= 0),
    currency TEXT NOT NULL DEFAULT '' CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
    cost_note TEXT NOT NULL DEFAULT '' CHECK (length(cost_note) <= 300),
    placement TEXT NOT NULL DEFAULT 'GTM_EVENT_PLACEMENT_UNKNOWN'
        CONSTRAINT gtm_events_placement_known CHECK (placement IN ('GTM_EVENT_PLACEMENT_HOME', 'GTM_EVENT_PLACEMENT_FLAGSHIP',
            'GTM_EVENT_PLACEMENT_HIGH_VALUE', 'GTM_EVENT_PLACEMENT_ONLINE', 'GTM_EVENT_PLACEMENT_UNKNOWN')),
    placement_reason TEXT NOT NULL DEFAULT '' CHECK (length(placement_reason) <= 1000),
    audience_fit REAL CHECK (audience_fit BETWEEN 0 AND 1),
    fit_reason TEXT NOT NULL DEFAULT '' CHECK (length(fit_reason) <= 1000),
    size_note TEXT NOT NULL DEFAULT '' CHECK (length(size_note) <= 300),
    cfp_url TEXT NOT NULL DEFAULT '' CHECK (cfp_url = '' OR (cfp_url ~ '^https?://' AND length(cfp_url) <= 2048)),
    cfp_deadline DATE,
    status TEXT NOT NULL DEFAULT 'GTM_EVENT_STATUS_CONSIDERING'
        CONSTRAINT gtm_events_status_known CHECK (status IN ('GTM_EVENT_STATUS_SUGGESTED', 'GTM_EVENT_STATUS_CONSIDERING',
            'GTM_EVENT_STATUS_REGISTERED', 'GTM_EVENT_STATUS_ATTENDED', 'GTM_EVENT_STATUS_FOLLOWED_UP', 'GTM_EVENT_STATUS_SKIPPED')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 1000),
    -- Who last set the status (for an agent, the user it acted for), whether
    -- a person or an agent did, and when; '' and NULL until it first moves.
    status_changed_by TEXT NOT NULL DEFAULT '',
    status_changed_by_kind TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_events_status_changed_by_kind_known CHECK (status_changed_by_kind IN ('', 'GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    status_changed_at TIMESTAMPTZ,
    campaign_id TEXT,
    notes_md TEXT NOT NULL DEFAULT '' CHECK (length(notes_md) <= 20000),
    -- Where it came from: the finder's source kind and the record's id there
    -- (an ICS UID, a confs.tech url), and the source row; PERSON and '' for
    -- one a person or a chat added.
    source_kind TEXT NOT NULL DEFAULT 'GTM_EVENT_SOURCE_KIND_PERSON'
        CONSTRAINT gtm_events_source_kind_known CHECK (source_kind IN ('GTM_EVENT_SOURCE_KIND_PERSON', 'GTM_EVENT_SOURCE_KIND_CONFS_TECH',
            'GTM_EVENT_SOURCE_KIND_ICAL', 'GTM_EVENT_SOURCE_KIND_RSS', 'GTM_EVENT_SOURCE_KIND_WEB')),
    source_ref TEXT NOT NULL DEFAULT '' CHECK (length(source_ref) <= 300),
    source_id TEXT,
    name_norm TEXT GENERATED ALWAYS AS (lower(regexp_replace(btrim(name), '\s+', ' ', 'g'))) STORED,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_by_kind TEXT NOT NULL
        CONSTRAINT gtm_events_created_by_kind_known CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    updated_by_kind TEXT NOT NULL
        CONSTRAINT gtm_events_updated_by_kind_known CHECK (updated_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_events_days_ordered CHECK (ends_on >= starts_on),
    CONSTRAINT gtm_events_instants_ordered CHECK (starts_at IS NULL OR ends_at IS NULL OR ends_at >= starts_at),
    CONSTRAINT gtm_events_coordinates_paired CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CONSTRAINT gtm_events_cost_has_currency CHECK (cost_minor IS NULL OR currency <> ''),
    CONSTRAINT gtm_events_high_value_has_reason CHECK (placement <> 'GTM_EVENT_PLACEMENT_HIGH_VALUE' OR btrim(placement_reason) <> ''),
    CONSTRAINT gtm_events_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE SET NULL (campaign_id),
    CONSTRAINT gtm_events_source_same_org_fkey FOREIGN KEY (org_id, source_id)
        REFERENCES gtm_event_sources (org_id, id) ON DELETE SET NULL (source_id),
    -- The target of the event contacts' and items' same-org event links.
    CONSTRAINT gtm_events_org_id_id_key UNIQUE (org_id, id)
);
-- A person's notes on an event (who they plan to see, what they spent):
-- kept from the read-only role.
COMMENT ON COLUMN gtm_events.notes_md IS 'forge:secret';
CREATE UNIQUE INDEX gtm_events_org_source_ref_key ON gtm_events (org_id, source_kind, source_ref) WHERE source_ref <> '';
CREATE UNIQUE INDEX gtm_events_org_name_day_key ON gtm_events (org_id, name_norm, starts_on);
CREATE INDEX gtm_events_org_starts_on_idx ON gtm_events (org_id, starts_on);
CREATE INDEX gtm_events_org_status_idx ON gtm_events (org_id, status);
CREATE INDEX gtm_events_org_cfp_idx ON gtm_events (org_id, cfp_deadline) WHERE cfp_deadline IS NOT NULL;
CREATE INDEX gtm_events_org_campaign_idx ON gtm_events (org_id, campaign_id) WHERE campaign_id IS NOT NULL;
CREATE INDEX gtm_events_org_source_idx ON gtm_events (org_id, source_id) WHERE source_id IS NOT NULL;

-- A contact met at (or speaking at, organizing, sponsoring) an event, once
-- per event. note_md is a person's note about them (what was discussed):
-- what a follow-up is drafted from. follow_up_item_id is the item that
-- followed them up; deleting it unlinks it.
CREATE TABLE gtm_event_contacts (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    event_id TEXT NOT NULL,
    contact_id TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'GTM_EVENT_CONTACT_ROLE_MET'
        CONSTRAINT gtm_event_contacts_role_known CHECK (role IN ('GTM_EVENT_CONTACT_ROLE_MET', 'GTM_EVENT_CONTACT_ROLE_SPEAKER',
            'GTM_EVENT_CONTACT_ROLE_ORGANIZER', 'GTM_EVENT_CONTACT_ROLE_SPONSOR')),
    note_md TEXT NOT NULL DEFAULT '' CHECK (length(note_md) <= 4000),
    follow_up_item_id TEXT,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_by_kind TEXT NOT NULL
        CONSTRAINT gtm_event_contacts_created_by_kind_known CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, event_id, contact_id),
    CONSTRAINT gtm_event_contacts_event_same_org_fkey FOREIGN KEY (org_id, event_id)
        REFERENCES gtm_events (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_event_contacts_contact_same_org_fkey FOREIGN KEY (org_id, contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_event_contacts_follow_up_same_org_fkey FOREIGN KEY (org_id, follow_up_item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE SET NULL (follow_up_item_id)
);
COMMENT ON COLUMN gtm_event_contacts.note_md IS 'forge:secret';
-- "Met at" on a contact, and the contact cascade.
CREATE INDEX gtm_event_contacts_org_contact_idx ON gtm_event_contacts (org_id, contact_id);
-- The send's FOLLOWED_UP check, and the item cascade.
CREATE INDEX gtm_event_contacts_org_follow_up_idx ON gtm_event_contacts (org_id, follow_up_item_id) WHERE follow_up_item_id IS NOT NULL;

-- The event preferences, on the org's settings row (written with the same
-- revision as the rest of it).
ALTER TABLE gtm_org_settings
    ADD COLUMN event_home_label TEXT NOT NULL DEFAULT '',
    ADD COLUMN event_home_cities TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN event_home_lat DOUBLE PRECISION,
    ADD COLUMN event_home_lon DOUBLE PRECISION,
    ADD COLUMN event_home_radius_km INTEGER NOT NULL DEFAULT 0,
    -- The IANA zone a timed feed event's day is read in ('' is UTC).
    ADD COLUMN event_home_time_zone TEXT NOT NULL DEFAULT '',
    ADD COLUMN event_elsewhere_rule_md TEXT NOT NULL DEFAULT '',
    ADD COLUMN event_flagships TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN event_topics TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_home_label_len
    CHECK (length(event_home_label) <= 200) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_home_cities_len
    CHECK (cardinality(event_home_cities) <= 50) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_home_point
    CHECK ((event_home_lat IS NULL) = (event_home_lon IS NULL)
        AND (event_home_lat IS NULL OR event_home_lat BETWEEN -90 AND 90)
        AND (event_home_lon IS NULL OR event_home_lon BETWEEN -180 AND 180)) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_home_radius
    CHECK (event_home_radius_km BETWEEN 0 AND 1000) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_home_time_zone_len
    CHECK (length(event_home_time_zone) <= 64) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_elsewhere_rule_len
    CHECK (length(event_elsewhere_rule_md) <= 4000) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_flagships_len
    CHECK (cardinality(event_flagships) <= 100) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_event_topics_len
    CHECK (cardinality(event_topics) <= 30) NOT VALID;
