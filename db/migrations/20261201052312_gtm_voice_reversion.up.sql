-- forge:backward-compatible — three new tables, a nullable column with no default and a same-org foreign key on gtm_items, and a UNIQUE (org_id, id) on gtm_claims (id is already its primary key, so no row can violate it); the previous release never names any of them, its inserts leave angle_id NULL, and its reads select named columns.

-- Migration: gtm_voice
-- Created: 2026-11-30T20:23:36Z
--
-- The org's voice and messaging (GtmService GetStyleGuides, ListAngles and
-- the rest, proto/reliant/v1/gtm_voice.proto), which the drafting brief an
-- agent reads before it writes anything is assembled from
-- (internal/gtm/brief.go):
--
--   gtm_style_guides     one table for every style scope: the org's voice
--                        (ORG, scope_ref ''), a channel's tone (CHANNEL, a
--                        gtm_channels id), a format's style (FORMAT, a
--                        GtmItemFormat value name, e.g. the blog style is
--                        FORMAT GTM_ITEM_FORMAT_LONG_POST) and an angle's
--                        (ANGLE, a gtm_angles id). Markdown a person writes;
--                        nothing is seeded.
--   gtm_angles           named messaging angles under Positioning: who they
--                        speak to, their key points, do's and don'ts. An
--                        agent drafts and edits DRAFT ones; a person makes
--                        them ACTIVE or ARCHIVED and edits those.
--   gtm_angle_claims     an angle's proof facts: links to the org's claims.
--   gtm_campaign_angles  the angle a campaign's items are drafted under, per
--                        contact segment; '' is the campaign's default, the
--                        only segment written so far.
--   gtm_items.angle_id   the angle an item is drafted under (NULL: the
--                        campaign's default).
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign key
-- on (org_id, <link>), so a row can only link a row of its own org; enum
-- columns store the GtmService enum value NAMES; revision is the
-- optimistic-concurrency counter (1 on insert, UPDATE … WHERE revision =
-- $expected sets revision + 1). A style guide's scope_ref names a channel or
-- an angle by id, which no single foreign key can cover: the service checks
-- it against the org inside the write's transaction.
--
-- gtm_claims gains UNIQUE (org_id, id), the target of gtm_angle_claims'
-- same-org claim link. id is its primary key, so the constraint holds for
-- every existing row; building its index scans the registry under the lock
-- (one small table per allowlisted org). gtm_items.angle_id is NULL on every
-- existing row, so validating its foreign key reads nothing it can refuse.
-- Its index (the items drafted under an angle, and the angle's ON DELETE)
-- is built here too: every existing row has angle_id NULL, so the partial
-- index is empty and its build reads the table once under the lock.
-- lock_timeout bounds the wait behind a long transaction, and
-- the next deploy retries. The new tables are empty, so their indexes are
-- built here, in the transaction that creates them.
--
-- Post-deploy verification (prod): the tables exist and are empty, and the
-- column is there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm voice tables" \
--     "SELECT (SELECT count(*) FROM gtm_style_guides), (SELECT count(*) FROM gtm_angles), (SELECT count(*) FROM gtm_angle_claims), (SELECT count(*) FROM gtm_campaign_angles), (SELECT count(*) FROM gtm_items WHERE angle_id IS NOT NULL)"
--
-- Rollback: none needed. The previous release never names these tables, the
-- column or the constraint; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

-- The target of gtm_angle_claims' same-org claim link.
ALTER TABLE gtm_claims ADD CONSTRAINT gtm_claims_org_id_id_key UNIQUE (org_id, id);

-- A messaging angle. key is a slug, unique in the org and fixed at creation.
-- key_points, dos and donts are short lines (at most 20 each; their length
-- is the service's), none empty.
CREATE TABLE gtm_angles (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    key TEXT NOT NULL CONSTRAINT gtm_angles_key_slug CHECK (key ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    name TEXT NOT NULL CHECK (btrim(name) <> ''),
    -- Who it speaks to, and what they care about (markdown).
    audience_md TEXT NOT NULL DEFAULT '',
    key_points TEXT[] NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_angles_key_points_lines CHECK (cardinality(key_points) <= 20 AND NOT ('' = ANY (key_points)) AND array_position(key_points, NULL) IS NULL),
    dos TEXT[] NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_angles_dos_lines CHECK (cardinality(dos) <= 20 AND NOT ('' = ANY (dos)) AND array_position(dos, NULL) IS NULL),
    donts TEXT[] NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_angles_donts_lines CHECK (cardinality(donts) <= 20 AND NOT ('' = ANY (donts)) AND array_position(donts, NULL) IS NULL),
    status TEXT NOT NULL DEFAULT 'GTM_ANGLE_STATUS_DRAFT'
        CHECK (status IN ('GTM_ANGLE_STATUS_DRAFT', 'GTM_ANGLE_STATUS_ACTIVE', 'GTM_ANGLE_STATUS_ARCHIVED')),
    -- Who added it: an agent (a GTM tool or an access token) or a person.
    source TEXT NOT NULL CHECK (source IN ('GTM_ANGLE_SOURCE_AGENT', 'GTM_ANGLE_SOURCE_PERSON')),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_angles_org_id_key_key UNIQUE (org_id, key),
    -- The target of the same-org angle links below.
    CONSTRAINT gtm_angles_org_id_id_key UNIQUE (org_id, id)
);
COMMENT ON COLUMN gtm_angles.key IS 'forge:immutable';
CREATE INDEX gtm_angles_org_id_status_idx ON gtm_angles (org_id, status);

-- An angle's proof fact: one of the org's claims. Deleting the angle (or
-- the claim) deletes the link.
CREATE TABLE gtm_angle_claims (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    angle_id TEXT NOT NULL,
    claim_id TEXT NOT NULL,
    -- 1-based order among the angle's proof facts.
    position INTEGER NOT NULL CHECK (position > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_angle_claims_angle_same_org_fkey FOREIGN KEY (org_id, angle_id)
        REFERENCES gtm_angles (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_angle_claims_claim_same_org_fkey FOREIGN KEY (org_id, claim_id)
        REFERENCES gtm_claims (org_id, id) ON DELETE CASCADE,
    -- Each claim once per angle; also the (org_id, angle_id) list's index.
    CONSTRAINT gtm_angle_claims_org_id_angle_id_claim_id_key UNIQUE (org_id, angle_id, claim_id)
);
CREATE INDEX gtm_angle_claims_org_id_claim_id_idx ON gtm_angle_claims (org_id, claim_id);

-- A style guide: the markdown for one scope. ORG has no scope_ref; FORMAT's
-- is a format's value name; CHANNEL's and ANGLE's an id of the org's
-- channels or angles (the service checks it). A guide emptied stays a row.
CREATE TABLE gtm_style_guides (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    scope TEXT NOT NULL
        CHECK (scope IN ('GTM_STYLE_SCOPE_ORG', 'GTM_STYLE_SCOPE_CHANNEL', 'GTM_STYLE_SCOPE_FORMAT', 'GTM_STYLE_SCOPE_ANGLE')),
    scope_ref TEXT NOT NULL DEFAULT '',
    guide_md TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_style_guides_scope_ref_shape CHECK (CASE scope
        WHEN 'GTM_STYLE_SCOPE_ORG' THEN scope_ref = ''
        WHEN 'GTM_STYLE_SCOPE_FORMAT' THEN scope_ref IN ('GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER')
        ELSE scope_ref <> ''
    END),
    -- An org holds one guide per scope; also the org's list index.
    CONSTRAINT gtm_style_guides_org_id_scope_scope_ref_key UNIQUE (org_id, scope, scope_ref),
    CONSTRAINT gtm_style_guides_org_id_id_key UNIQUE (org_id, id)
);

-- The angle a campaign's items are drafted under, per contact segment (a
-- slug, as gtm_contacts.segment will be); '' is the campaign's default.
-- Deleting the campaign or the angle deletes the pick. revision is the
-- pick's optimistic-concurrency counter: a writer names the one it read (0
-- for no pick yet), so two people picking at once cannot overwrite each
-- other unseen.
CREATE TABLE gtm_campaign_angles (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    campaign_id TEXT NOT NULL,
    segment TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_campaign_angles_segment_slug CHECK (segment = '' OR segment ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    angle_id TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- A cleared pick retains its revision to reject stale writers after recreation.
    cleared BOOLEAN NOT NULL DEFAULT false,
    CONSTRAINT gtm_campaign_angles_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_campaign_angles_angle_same_org_fkey FOREIGN KEY (org_id, angle_id)
        REFERENCES gtm_angles (org_id, id) ON DELETE CASCADE,
    -- One angle per (campaign, segment); also the campaign's lookup index.
    CONSTRAINT gtm_campaign_angles_org_id_campaign_id_segment_key UNIQUE (org_id, campaign_id, segment)
);
CREATE INDEX gtm_campaign_angles_org_id_angle_id_idx ON gtm_campaign_angles (org_id, angle_id);

ALTER TABLE gtm_items ADD COLUMN angle_id TEXT;
COMMENT ON COLUMN gtm_items.angle_id IS
    'The gtm_angles row the item is drafted under; NULL for the campaign''s default angle.';
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_angle_same_org_fkey FOREIGN KEY (org_id, angle_id)
    REFERENCES gtm_angles (org_id, id) ON DELETE SET NULL (angle_id);
CREATE INDEX gtm_items_org_id_angle_id_idx ON gtm_items (org_id, angle_id) WHERE angle_id IS NOT NULL;
