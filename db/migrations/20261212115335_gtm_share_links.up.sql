-- forge:backward-compatible — two new tables only; older releases never name them

-- Migration: gtm_share_links
-- Created: 2026-12-11T05:15:28Z
--
-- GTM share links (research/gtm/phase4/design-repo-free-gtm.md §2.3, G3):
-- a link that publishes one GTM item (its text as a person approved it) or
-- one asset to whoever holds the URL, at https://<share origin>/s/<token>,
-- served by the API on a separate share origin (GtmConfig.share_origin).
--
-- gtm_share_links is one link. Only the SHA-256 of its 128-bit random token
-- is stored (token_hash); the token is shown once, when the link is made.
-- An agent makes links in DRAFT; only a person activates one (ACTIVE: it
-- serves) or revokes it (REVOKED: final). An item link serves the snapshot
-- taken when it was activated (snapshot_*), never the live item, so a later
-- edit never changes what a recipient already has. A per-recipient link
-- names its contact (recipient_contact_id) and a label for it frozen at
-- creation (recipient_label), so "who opened it" is our own link's record.
--
-- gtm_share_views is one open of an ACTIVE link: when, whether a page view
-- or a file download, and a coarse client class read from the user agent
-- (browser, mail scanner, link preview). Nothing else: no address, no
-- cookie, no user agent string. A link stores at most a bounded number of
-- view rows (views_recorded); its counters keep counting past it.
--
-- Tenancy: org_id has no foreign key (orgs live in control-plane); the item
-- and contact links are composite (org_id, id) foreign keys, so a row only
-- links rows of its own org. gtm_assets has no (org_id, id) key, so the
-- asset link is its primary key and the service checks the org when it
-- makes the link. Deleting an item or an asset deletes its links and their
-- views; deleting a contact keeps the link and its frozen label.
--
-- Post-deploy verification (prod): both tables exist:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_share_links" "SELECT count(*) FROM gtm_share_links"
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE gtm_share_links (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    target_kind TEXT NOT NULL CHECK (target_kind IN ('GTM_SHARE_TARGET_KIND_ITEM', 'GTM_SHARE_TARGET_KIND_ASSET')),
    item_id TEXT,
    asset_id TEXT,
    -- Lowercase hex SHA-256 of the token; the token itself is never stored.
    token_hash TEXT NOT NULL CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    status TEXT NOT NULL CHECK (status IN ('GTM_SHARE_LINK_STATUS_DRAFT',
        'GTM_SHARE_LINK_STATUS_ACTIVE', 'GTM_SHARE_LINK_STATUS_REVOKED')),
    recipient_contact_id TEXT,
    recipient_label TEXT NOT NULL DEFAULT '' CHECK (length(recipient_label) <= 300),
    label TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    -- An item link's content as activated: its title, markdown, the
    -- markdown's SHA-256 and the item revision it was taken from.
    snapshot_title TEXT NOT NULL DEFAULT '',
    snapshot_md TEXT,
    snapshot_sha256 TEXT CHECK (snapshot_sha256 ~ '^[0-9a-f]{64}$'),
    snapshot_revision INTEGER,
    expires_at TIMESTAMPTZ,
    -- An asset link: whether the file may be downloaded, or only shown
    -- inline (images and video).
    allow_download BOOLEAN NOT NULL DEFAULT true,
    -- Whether the first open puts a notice in its creator's Inbox.
    notify_on_view BOOLEAN NOT NULL DEFAULT true,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_by_kind TEXT NOT NULL CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    -- The agent's chat that made the link ('' for a person's).
    created_chat_id TEXT NOT NULL DEFAULT '',
    activated_by TEXT NOT NULL DEFAULT '',
    activated_at TIMESTAMPTZ,
    revoked_by TEXT NOT NULL DEFAULT '',
    revoked_at TIMESTAMPTZ,
    -- Opens by a person's browser (mail scanners and link previews are
    -- recorded as views but not counted here).
    view_count INTEGER NOT NULL DEFAULT 0 CHECK (view_count >= 0),
    first_viewed_at TIMESTAMPTZ,
    last_viewed_at TIMESTAMPTZ,
    -- How many gtm_share_views rows the link has stored (bounded).
    views_recorded INTEGER NOT NULL DEFAULT 0 CHECK (views_recorded >= 0),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_share_links_org_id_id_key UNIQUE (org_id, id),
    CONSTRAINT gtm_share_links_token_hash_key UNIQUE (token_hash),
    CONSTRAINT gtm_share_links_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_share_links_asset_fkey FOREIGN KEY (asset_id)
        REFERENCES gtm_assets (id) ON DELETE CASCADE,
    CONSTRAINT gtm_share_links_contact_same_org_fkey FOREIGN KEY (org_id, recipient_contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE SET NULL (recipient_contact_id),
    -- Exactly the target its kind names.
    CONSTRAINT gtm_share_links_target CHECK (
        (target_kind = 'GTM_SHARE_TARGET_KIND_ITEM' AND item_id IS NOT NULL AND asset_id IS NULL)
        OR (target_kind = 'GTM_SHARE_TARGET_KIND_ASSET' AND asset_id IS NOT NULL AND item_id IS NULL)),
    -- An active or revoked link was activated by a person, and an item
    -- link carries the snapshot it serves.
    CONSTRAINT gtm_share_links_activated CHECK (
        status = 'GTM_SHARE_LINK_STATUS_DRAFT'
        OR (activated_by <> '' AND activated_at IS NOT NULL
            AND (target_kind <> 'GTM_SHARE_TARGET_KIND_ITEM'
                 OR (snapshot_md IS NOT NULL AND snapshot_sha256 IS NOT NULL AND snapshot_revision IS NOT NULL)))
        OR (status = 'GTM_SHARE_LINK_STATUS_REVOKED' AND activated_by = '')),
    CONSTRAINT gtm_share_links_revoked CHECK (
        status <> 'GTM_SHARE_LINK_STATUS_REVOKED' OR (revoked_by <> '' AND revoked_at IS NOT NULL))
);
CREATE INDEX gtm_share_links_org_item_idx ON gtm_share_links (org_id, item_id, created_at DESC) WHERE item_id IS NOT NULL;
CREATE INDEX gtm_share_links_org_asset_idx ON gtm_share_links (org_id, asset_id, created_at DESC) WHERE asset_id IS NOT NULL;
CREATE INDEX gtm_share_links_org_contact_idx ON gtm_share_links (org_id, recipient_contact_id) WHERE recipient_contact_id IS NOT NULL;
COMMENT ON COLUMN gtm_share_links.token_hash IS 'forge:readable SHA-256 of the link token; the token is never stored, and its hash cannot open the link';

CREATE TABLE gtm_share_views (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    link_id TEXT NOT NULL,
    viewed_at TIMESTAMPTZ NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('GTM_SHARE_VIEW_KIND_VIEW', 'GTM_SHARE_VIEW_KIND_DOWNLOAD')),
    client TEXT NOT NULL CHECK (client IN ('GTM_SHARE_CLIENT_BROWSER', 'GTM_SHARE_CLIENT_MAIL_SCANNER',
        'GTM_SHARE_CLIENT_LINK_PREVIEW', 'GTM_SHARE_CLIENT_OTHER')),
    CONSTRAINT gtm_share_views_link_same_org_fkey FOREIGN KEY (org_id, link_id)
        REFERENCES gtm_share_links (org_id, id) ON DELETE CASCADE
);
CREATE INDEX gtm_share_views_org_link_idx ON gtm_share_views (org_id, link_id, viewed_at DESC);
