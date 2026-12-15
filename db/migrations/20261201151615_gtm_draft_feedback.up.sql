-- forge:backward-compatible — a new table, and four columns on gtm_items with constant defaults (or NULL) and a NOT VALID CHECK on one of them (validated in 20261201151616_gtm_draft_feedback_validate); the previous release never names any of them, its inserts get the defaults, and its reads select named columns.

-- Migration: gtm_draft_feedback
-- Created: 2026-12-01T15:16:15Z
--
-- Learning capture (internal/gtm/feedback.go): what people change in the
-- drafts agents write, so the next drafts need less of it. Capture only;
-- proposing and accepting style rules from it is a later change.
--
--   gtm_items.agent_body_md, agent_subject, agent_saved_at
--                        the last content an agent saved on the item (a
--                        snapshot of body_md and email_subject, and when):
--                        what a person's edit is measured against. Empty
--                        until an agent saves the item.
--   gtm_items.style_version
--                        the org's style version the agent drafted under; 0
--                        until style versions exist.
--   gtm_draft_feedback   one row per person act on an agent-drafted item:
--                        an EDIT of its content, a REJECT (sent back from
--                        review to draft), or an approval, as is or after
--                        edits. Each holds the agent's text (before_md), the
--                        person's (after_md) and their word-level edit
--                        distance. Written in the same transaction as the
--                        item change it records.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); links are composite foreign keys
-- on (org_id, <link>), so feedback can only name rows of its own org; kind
-- and format store the GtmService enum value NAMES.
--
-- The texts are org content a person or an agent wrote: they are kept from
-- the read-only role (forge:secret), as gtm_items.email_to is.
--
-- The new columns have constant defaults (or none), so ADD COLUMN is a
-- catalog change, not a rewrite. The style_version CHECK is added NOT
-- VALID, so the ACCESS EXCLUSIVE lock is held only for the catalog change,
-- never for a scan of gtm_items;
-- 20261201151616_gtm_draft_feedback_validate validates the existing rows
-- (all 0) in its own transaction. lock_timeout bounds the wait behind a
-- long transaction, and the next deploy retries. The table is new and
-- empty, so its CHECKs hold from the start and its indexes are built here,
-- in the transaction that creates it.
--
-- Post-deploy verification (prod): the table exists and is empty, and the
-- columns are there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm draft feedback" \
--     "SELECT (SELECT count(*) FROM gtm_draft_feedback), (SELECT count(*) FROM gtm_items WHERE agent_saved_at IS NOT NULL OR style_version <> 0)"
--
-- Rollback: none needed. The previous release never names the table or the
-- columns; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items
    ADD COLUMN agent_body_md TEXT NOT NULL DEFAULT '',
    ADD COLUMN agent_subject TEXT NOT NULL DEFAULT '',
    ADD COLUMN agent_saved_at TIMESTAMPTZ,
    ADD COLUMN style_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_style_version_nonnegative
    CHECK (style_version >= 0) NOT VALID;
COMMENT ON COLUMN gtm_items.agent_body_md IS 'forge:secret';
COMMENT ON COLUMN gtm_items.agent_subject IS 'forge:secret';

-- One person act on an agent-drafted item. Deleting the item deletes its
-- feedback; a campaign, channel or angle deleted later leaves the row with
-- that link unset.
CREATE TABLE gtm_draft_feedback (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    item_id TEXT NOT NULL,
    -- The item's campaign, channel, format and angle when the act happened,
    -- so feedback can be cut by them after the item moves on.
    campaign_id TEXT,
    channel_id TEXT,
    format TEXT NOT NULL
        CHECK (format IN ('GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER')),
    angle_id TEXT,
    kind TEXT NOT NULL
        CHECK (kind IN ('GTM_DRAFT_FEEDBACK_KIND_EDIT', 'GTM_DRAFT_FEEDBACK_KIND_REJECT', 'GTM_DRAFT_FEEDBACK_KIND_APPROVED_AS_IS', 'GTM_DRAFT_FEEDBACK_KIND_APPROVED_AFTER_EDIT')),
    -- The agent's text and the person's (empty for a REJECT), each the
    -- subject and body as one text, at most 20000 characters (cut).
    before_md TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_draft_feedback_before_md_len CHECK (length(before_md) <= 20000),
    after_md TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_draft_feedback_after_md_len CHECK (length(after_md) <= 20000),
    -- Why, in the person's words; '' for none given.
    reason TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_draft_feedback_reason_len CHECK (length(reason) <= 2000),
    -- Word-level Levenshtein distance from before_md to after_md, and the
    -- same over the longer text's word count (0 when both are empty).
    distance INTEGER NOT NULL DEFAULT 0 CHECK (distance >= 0),
    distance_norm REAL NOT NULL DEFAULT 0 CHECK (distance_norm >= 0 AND distance_norm <= 1),
    style_version INTEGER NOT NULL DEFAULT 0 CHECK (style_version >= 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_draft_feedback_as_is_is_zero CHECK (kind <> 'GTM_DRAFT_FEEDBACK_KIND_APPROVED_AS_IS' OR distance = 0),
    CONSTRAINT gtm_draft_feedback_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_draft_feedback_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE SET NULL (campaign_id),
    CONSTRAINT gtm_draft_feedback_channel_same_org_fkey FOREIGN KEY (org_id, channel_id)
        REFERENCES gtm_channels (org_id, id) ON DELETE SET NULL (channel_id),
    CONSTRAINT gtm_draft_feedback_angle_same_org_fkey FOREIGN KEY (org_id, angle_id)
        REFERENCES gtm_angles (org_id, id) ON DELETE SET NULL (angle_id),
    CONSTRAINT gtm_draft_feedback_org_id_id_key UNIQUE (org_id, id)
);
COMMENT ON COLUMN gtm_draft_feedback.before_md IS 'forge:secret';
COMMENT ON COLUMN gtm_draft_feedback.after_md IS 'forge:secret';
COMMENT ON COLUMN gtm_draft_feedback.reason IS 'forge:secret';
CREATE INDEX gtm_draft_feedback_org_id_created_at_idx ON gtm_draft_feedback (org_id, created_at DESC);
CREATE INDEX gtm_draft_feedback_org_id_channel_id_format_idx ON gtm_draft_feedback (org_id, channel_id, format);
-- The item's feedback (and its ON DELETE CASCADE).
CREATE INDEX gtm_draft_feedback_org_id_item_id_idx ON gtm_draft_feedback (org_id, item_id, created_at);
