-- forge:backward-compatible — new table only; older releases never read it

-- Migration: gtm_blogs
-- Created: 2026-12-11T09:50:24Z
--
-- The hosted GTM blog (research/gtm/phase4/design-repo-free-gtm.md §2.4, D5):
-- one per org. reliant renders the whole site (index, posts, feed, sitemap)
-- from the org's published posts (gtm_publications rows of source HOSTED_BLOG)
-- and control-plane publishes it as a platform-owned static site
-- (StaticSiteInternalService.PublishOrgSite). This row holds the blog's
-- settings, the channel it publishes, where control-plane hosts it, and the
-- two versions a publish converges on:
--   content_version   bumped by every change to what the site shows (a post
--                     published or withdrawn, a settings edit);
--   published_version the content_version the live site was rendered from.
-- A publish renders at content_version V and, once control-plane has it,
-- moves published_version to V only if it is higher, so two publishes racing
-- each other never leave the live site behind the database: the later render
-- has the higher version, and a render that lost the race sees
-- content_version > its own and renders again.
--
-- Tenancy: org_id has no foreign key (orgs live in control-plane); the
-- channel link is a composite (org_id, id) foreign key, so a blog only names
-- its own org's channel.
--
-- Post-deploy verification (prod): the table exists:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_blogs" "SELECT count(*) FROM gtm_blogs"
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE gtm_blogs (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    -- What the site shows: its title, a one-line description and the author
    -- line on each post.
    title TEXT NOT NULL CHECK (title <> '' AND length(title) <= 120),
    description TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    author TEXT NOT NULL DEFAULT '' CHECK (length(author) <= 120),
    -- The channel whose approved long posts are published to the blog: an
    -- INTEGRATED channel of integration kind hosted_blog.
    channel_id TEXT,
    -- Where control-plane hosts it (StaticSiteInternalService's OrgSiteInfo):
    -- empty until the first publish.
    site_project TEXT NOT NULL DEFAULT '',
    site_environment TEXT NOT NULL DEFAULT '',
    site_environment_id TEXT NOT NULL DEFAULT '',
    -- The platform hostname, and the first live custom domain bound to the
    -- site; the site's canonical address is the custom domain when there is
    -- one.
    hostname TEXT NOT NULL DEFAULT '' CHECK (hostname = '' OR hostname ~ '^[a-z0-9.-]{1,253}$'),
    custom_domain TEXT NOT NULL DEFAULT '' CHECK (custom_domain = '' OR custom_domain ~ '^[a-z0-9.-]{1,253}$'),
    release_digest TEXT NOT NULL DEFAULT '',
    content_version BIGINT NOT NULL DEFAULT 1 CHECK (content_version > 0),
    published_version BIGINT NOT NULL DEFAULT 0 CHECK (published_version >= 0 AND published_version <= content_version),
    last_published_at TIMESTAMPTZ,
    -- Why the last publish did not go live: a fixed code, never provider
    -- text ('' when it did).
    last_publish_error TEXT NOT NULL DEFAULT '' CHECK (length(last_publish_error) <= 64),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_blogs_org_id_key UNIQUE (org_id),
    CONSTRAINT gtm_blogs_channel_same_org_fkey FOREIGN KEY (org_id, channel_id)
        REFERENCES gtm_channels (org_id, id) ON DELETE SET NULL (channel_id)
);
COMMENT ON COLUMN gtm_blogs.release_digest IS 'forge:readable the live static site release digest (an OCI content address), not a credential';
