-- forge:backward-compatible — new table only; older releases never read it, and on success an item gets PUBLISHED + published_url, which older releases already understand for non-email items

-- Migration: gtm_publications
-- Created: 2026-12-09T19:55:09Z
--
-- GTM social publishing (research/gtm/phase4/design-social-publishing.md,
-- §5.1): one row per attempt to publish a GTM item (a SHORT_POST or
-- LONG_POST) to an INTEGRATED social channel (LinkedIn first), behind a
-- person's press on a content-hashed approval card. Publishing mirrors the
-- email send: hold (a HELD row binding the approved hash), post outside any
-- transaction, record (PUBLISHED with the network's post id and URL, and the
-- item PUBLISHED + published_url in the same transaction). A post that may
-- have gone out stays HELD (in doubt) until a person settles it.
--
-- The hold lives here and never in gtm_items.approval_hash: every client
-- reads a non-empty approval_hash on an unsent item as an email send in
-- doubt (and the schema allows it on email-type items only), so a publish
-- hold there would freeze every published post on older releases.
--
-- Inert: nothing reads or writes this table until the publishing service
-- methods ship. A rolling deploy's older replica does not know about a HELD
-- row, so it may let a person edit the held item; what went out is still
-- bound by the row's approval_hash and item_revision, and an edit only moves
-- the item's revision, so no later card matches the old hold.
--
-- Tenancy: org_id has no foreign key (orgs live in control-plane); the item
-- and channel links are composite (org_id, id) foreign keys, so a row only
-- links rows of its own org. Status and source store the enum value NAMES
-- (the proto lands with the service; the zero is never admitted).
--
-- Post-deploy verification (prod): the table exists and is empty until
-- publishing ships:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_publications" "SELECT count(*) FROM gtm_publications"
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE gtm_publications (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    item_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    -- The integration catalog id the channel publishes through ('linkedin').
    integration_kind TEXT NOT NULL CHECK (integration_kind ~ '^[a-z0-9][a-z0-9_.-]{0,63}$'),
    -- The presser's own connection the post goes out on.
    connection_id TEXT NOT NULL CHECK (connection_id <> ''),
    -- The network's account id (urn:li:person:<sub>) and the name the card showed.
    external_account_id TEXT NOT NULL DEFAULT '',
    external_account_label TEXT NOT NULL DEFAULT '',
    -- The item revision and card hash the press approved.
    item_revision INTEGER NOT NULL CHECK (item_revision > 0),
    approval_hash TEXT NOT NULL CHECK (approval_hash <> ''),
    status TEXT NOT NULL CHECK (status IN ('GTM_PUBLICATION_STATUS_HELD',
        'GTM_PUBLICATION_STATUS_PUBLISHED', 'GTM_PUBLICATION_STATUS_NOT_PUBLISHED')),
    -- The network's post id (urn:li:share:… / urn:li:ugcPost:…), and its public URL.
    external_post_id TEXT NOT NULL DEFAULT '',
    post_url TEXT CHECK (post_url ~ '^https://' AND length(post_url) <= 2048),
    -- Who pressed (the approver of record), and who settled an in-doubt publish.
    approved_by TEXT NOT NULL CHECK (approved_by <> ''),
    resolved_by TEXT NOT NULL DEFAULT '',
    -- Which door the press came through; RESOLVED is a person's settlement
    -- with the URL they found.
    source TEXT NOT NULL CHECK (source IN ('GTM_PUBLICATION_SOURCE_DIALOG',
        'GTM_PUBLICATION_SOURCE_AGENT_CARD', 'GTM_PUBLICATION_SOURCE_RESOLVED')),
    -- The agent run and tool call behind an AGENT_CARD press ('' otherwise).
    run_id TEXT NOT NULL DEFAULT '',
    tool_call_id TEXT NOT NULL DEFAULT '',
    -- Why a NOT_PUBLISHED attempt did not post: a fixed code, never provider text.
    failure_code TEXT NOT NULL DEFAULT '',
    held_at TIMESTAMPTZ NOT NULL,
    published_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_publications_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE RESTRICT,
    CONSTRAINT gtm_publications_channel_same_org_fkey FOREIGN KEY (org_id, channel_id)
        REFERENCES gtm_channels (org_id, id) ON DELETE RESTRICT,
    -- A PUBLISHED row carries its record: the network's post id (or a
    -- person's settlement), the URL and when.
    CONSTRAINT gtm_publications_published_has_record CHECK (
        status <> 'GTM_PUBLICATION_STATUS_PUBLISHED'
        OR (external_post_id <> '' OR source = 'GTM_PUBLICATION_SOURCE_RESOLVED')
           AND post_url IS NOT NULL AND published_at IS NOT NULL)
);
-- At most one live (held or published) publication per item and channel:
-- the database refuses a second post of the same item to the same network.
CREATE UNIQUE INDEX gtm_publications_one_live_idx ON gtm_publications (org_id, item_id, channel_id)
    WHERE status IN ('GTM_PUBLICATION_STATUS_HELD', 'GTM_PUBLICATION_STATUS_PUBLISHED');
CREATE INDEX gtm_publications_org_item_idx ON gtm_publications (org_id, item_id, created_at DESC);
COMMENT ON COLUMN gtm_publications.approval_hash IS 'forge:readable SHA-256 of the approved post text, account and revision; a content hash, not a credential';
