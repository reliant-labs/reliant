-- forge:backward-compatible — new columns with constant defaults (or nullable, with no default), a catalog-only change, one new table, and NOT VALID CHECKs every existing row meets at the defaults (validated in 20261211175806_gtm_utm_tagging_validate); the previous release never names any of them, its inserts get the defaults, and its reads select named columns.

-- Migration: gtm_utm_tagging
-- Created: 2026-12-11T08:08:55Z
--
-- Automatic UTM tagging of the links in GTM items
-- (research/gtm/phase4/design-utm-attribution.md, §6). Off until an org
-- turns it on: utm_tagging_enabled defaults to false, so nothing is tagged
-- and nothing stored is rewritten by this migration or the release.
--
--   gtm_campaigns.utm_campaign     the campaign's utm_campaign key, a slug
--                                  unique in the org; '' until the service
--                                  assigns one (from the name) the first time
--                                  an item of the campaign is tagged. The
--                                  partial unique index is built
--                                  concurrently in
--                                  20261211175805_gtm_utm_campaign_key_index.
--   gtm_campaign_utm_keys          every key a campaign has had, so the
--                                  attribution read still counts links that
--                                  went out under a key a person renamed
--                                  since, and no other campaign of the org
--                                  takes it.
--   gtm_channels.utm_source,       overrides of the derived source (the
--     utm_medium                   channel key) and medium; '' is derived.
--   gtm_channels.utm_skip          true never tags the channel's items, false
--                                  always does; NULL follows the org's
--                                  utm_skip_channel_types.
--   gtm_items.utm_tagging          AUTO, or OFF for an item a person keeps
--                                  untagged. Turning it OFF strips nothing.
--   gtm_org_settings.utm_*         the org's switch, the channel types it
--                                  skips (forum and community: tracking
--                                  parameters in a community post read as
--                                  promotion), and what an email's
--                                  utm_content is: CAMPAIGN (step-<n>, never
--                                  an item or person id) or OFF (emails are
--                                  never tagged).
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign key
-- on (org_id, <link>); enum columns store the GtmService enum value NAMES.
--
-- The CHECKs are added NOT VALID, so each ALTER TABLE holds its ACCESS
-- EXCLUSIVE lock for the catalog change only; every existing row holds the
-- defaults, which they admit. lock_timeout bounds the wait behind a long
-- transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the columns and the table are there, and
-- no org has turned tagging on yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm utm tagging" \
--     "SELECT (SELECT count(*) FROM gtm_org_settings WHERE utm_tagging_enabled), (SELECT count(*) FROM gtm_campaign_utm_keys), (SELECT count(*) FROM gtm_campaigns WHERE utm_campaign <> '')"
--
-- Rollback: none needed. The previous release never names the columns or
-- the table; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_campaigns ADD COLUMN utm_campaign TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_campaigns ADD CONSTRAINT gtm_campaigns_utm_campaign_slug
    CHECK (utm_campaign = '' OR utm_campaign ~ '^[a-z0-9][a-z0-9-]{0,63}$') NOT VALID;

ALTER TABLE gtm_channels
    ADD COLUMN utm_source TEXT NOT NULL DEFAULT '',
    ADD COLUMN utm_medium TEXT NOT NULL DEFAULT '',
    ADD COLUMN utm_skip BOOLEAN;
ALTER TABLE gtm_channels ADD CONSTRAINT gtm_channels_utm_source_slug
    CHECK (utm_source = '' OR utm_source ~ '^[a-z0-9][a-z0-9_-]{0,63}$') NOT VALID;
ALTER TABLE gtm_channels ADD CONSTRAINT gtm_channels_utm_medium_slug
    CHECK (utm_medium = '' OR utm_medium ~ '^[a-z0-9][a-z0-9_-]{0,63}$') NOT VALID;

ALTER TABLE gtm_items ADD COLUMN utm_tagging TEXT NOT NULL DEFAULT 'GTM_UTM_TAGGING_AUTO';
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_utm_tagging_known
    CHECK (utm_tagging IN ('GTM_UTM_TAGGING_AUTO', 'GTM_UTM_TAGGING_OFF')) NOT VALID;

ALTER TABLE gtm_org_settings
    ADD COLUMN utm_tagging_enabled BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN utm_skip_channel_types TEXT[] NOT NULL DEFAULT '{forum,community}',
    ADD COLUMN utm_email_content TEXT NOT NULL DEFAULT 'GTM_UTM_EMAIL_CONTENT_CAMPAIGN';
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_utm_skip_channel_types_slugs
    CHECK (array_to_string(utm_skip_channel_types, ' ') ~ '^([a-z0-9-]{1,32}( |$))*$' AND cardinality(utm_skip_channel_types) <= 32) NOT VALID;
ALTER TABLE gtm_org_settings ADD CONSTRAINT gtm_org_settings_utm_email_content_known
    CHECK (utm_email_content IN ('GTM_UTM_EMAIL_CONTENT_CAMPAIGN', 'GTM_UTM_EMAIL_CONTENT_OFF')) NOT VALID;

-- Every key a campaign has had, its current one included: written when the
-- service assigns a key and when a person renames it. The primary key keeps a
-- key to one campaign of the org for good, so a renamed campaign's old links
-- are never counted for another. Deleting the campaign deletes its keys.
CREATE TABLE gtm_campaign_utm_keys (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    utm_campaign TEXT NOT NULL CONSTRAINT gtm_campaign_utm_keys_slug CHECK (utm_campaign ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    campaign_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, utm_campaign),
    CONSTRAINT gtm_campaign_utm_keys_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE CASCADE
);
-- A campaign's keys, and the foreign key's cascade.
CREATE INDEX gtm_campaign_utm_keys_org_id_campaign_id_idx ON gtm_campaign_utm_keys (org_id, campaign_id);
