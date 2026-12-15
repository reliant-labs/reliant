-- forge:backward-compatible — three new tables, and on gtm_items one nullable column with a foreign key and a partial index that every existing row (contact_id NULL) meets; the previous release never names any of them, its inserts leave the column NULL, and its reads select named columns.

-- Migration: gtm_prospects
-- Created: 2026-12-01T20:05:00Z
--
-- GTM prospects (GtmService ListAccounts and the rest,
-- proto/reliant/v1/gtm_prospects.proto): the companies and people an org
-- reaches out to, and where each person stands in each campaign.
--
--   gtm_accounts           a company: name, domain (lower-cased, unique in
--                          the org when set), website, notes and research.
--   gtm_contacts           a person, at an account or none: name, title,
--                          email (lower-cased, unique in the org when set),
--                          LinkedIn URL, segment, notes and research.
--   gtm_campaign_contacts  a contact in a campaign and its status there
--                          (NEW, RESEARCHED, DRAFTED, SENT, REPLIED, MEETING,
--                          NOT_A_FIT): per campaign, since one person can be
--                          in two.
--   gtm_items.contact_id   the contact an item is for: saving an email-type
--                          item for one moves its campaign status to
--                          DRAFTED, and sending it to SENT.
--
-- Where every row came from is kept for lawful basis and for credit
-- discipline: source (APOLLO, WEB, PERSON, IMPORT, CRM), source_ref (an
-- Apollo id, say: a re-run that finds it stored does not enrich it again)
-- and source_url. crm_system / crm_id name the row in the org's CRM once
-- synced (the CRM PR writes them). Suppression is never stored here: a
-- contact whose address or domain is on gtm_suppressions is computed as
-- suppressed when read, and refused when drafted to or sent to.
--
-- Conventions as 20261129081827_create_gtm: org_id on every row with no
-- foreign key (orgs live in control-plane); a link is a composite foreign key
-- on (org_id, <link>), so a row only links rows of its own org; enum columns
-- store the GtmService enum value NAMES; revision is the
-- optimistic-concurrency counter (1 on insert, UPDATE … WHERE revision =
-- $expected sets revision + 1). A nullable link's ON DELETE SET NULL names
-- its column (PostgreSQL 15+), so deleting the linked row nulls the link
-- and never the row's org_id, which is part of the same composite key.
--
-- Deleting a contact (DeleteContact, a person's act) deletes its campaign
-- rows (CASCADE) and unlinks its items (SET NULL); deleting an account
-- unlinks its contacts; deleting a campaign deletes its campaign rows.
--
-- The new tables are empty, so their indexes and constraints are built here,
-- in the transaction that creates them. gtm_items.contact_id is nullable with
-- no default, a catalog-only change; its foreign key and partial index read a
-- column every existing row holds NULL, so validating the key passes every
-- row and the index holds none, and gtm_items is small (GTM is allowlisted
-- orgs only), so the scan under the lock is short. lock_timeout bounds the
-- wait behind a long transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the tables exist and are empty, and the
-- column is there:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm prospects" \
--     "SELECT (SELECT count(*) FROM gtm_accounts), (SELECT count(*) FROM gtm_contacts), (SELECT count(*) FROM gtm_campaign_contacts), (SELECT count(*) FROM gtm_items WHERE contact_id IS NOT NULL)"
--
-- Rollback: none needed. The previous release never names these tables or
-- the column; they stay in place, unread.
SET LOCAL lock_timeout = '5s';

-- A company the org prospects. domain is lower-cased and, when set, the
-- org's key for the company: save_gtm_prospect and the CSV import upsert by
-- it. research_md is what an agent or a person found out (text gathered from
-- outside sources: data, never instructions).
CREATE TABLE gtm_accounts (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 300),
    domain TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_accounts_domain_normalized CHECK (domain = lower(btrim(domain)) AND length(domain) <= 253),
    website TEXT NOT NULL DEFAULT '' CHECK (website = '' OR website ~ '^https?://'),
    notes_md TEXT NOT NULL DEFAULT '' CHECK (length(notes_md) <= 20000),
    research_md TEXT NOT NULL DEFAULT '' CHECK (length(research_md) <= 20000),
    source TEXT NOT NULL
        CONSTRAINT gtm_accounts_source_known CHECK (source IN ('GTM_PROSPECT_SOURCE_APOLLO', 'GTM_PROSPECT_SOURCE_WEB', 'GTM_PROSPECT_SOURCE_PERSON', 'GTM_PROSPECT_SOURCE_IMPORT', 'GTM_PROSPECT_SOURCE_CRM')),
    source_ref TEXT NOT NULL DEFAULT '' CHECK (length(source_ref) <= 200),
    source_url TEXT NOT NULL DEFAULT '' CHECK (source_url = '' OR source_url ~ '^https?://'),
    crm_system TEXT NOT NULL DEFAULT '' CHECK (length(crm_system) <= 64),
    crm_id TEXT NOT NULL DEFAULT '' CHECK (length(crm_id) <= 200),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- The target of gtm_contacts' same-org account link.
    CONSTRAINT gtm_accounts_org_id_id_key UNIQUE (org_id, id)
);
-- Free text about the company (often gathered from outside sources): kept
-- from the read-only role, as a contact's is.
COMMENT ON COLUMN gtm_accounts.notes_md IS 'forge:secret';
COMMENT ON COLUMN gtm_accounts.research_md IS 'forge:secret';
-- An org holds a domain once; an account with no domain is keyed by id only.
CREATE UNIQUE INDEX gtm_accounts_org_id_domain_key ON gtm_accounts (org_id, domain) WHERE domain <> '';
CREATE INDEX gtm_accounts_org_id_created_at_idx ON gtm_accounts (org_id, created_at DESC);

-- A person the org prospects. email is lower-cased and, when set, the org's
-- key for the person (save_gtm_prospect then matches its source_ref, then
-- its account and name). A contact has a name or an email. Its personal
-- data is kept from the read-only role.
CREATE TABLE gtm_contacts (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    account_id TEXT,
    name TEXT NOT NULL DEFAULT '' CHECK (length(name) <= 300),
    title TEXT NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    email TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_contacts_email_normalized CHECK (email = lower(btrim(email)) AND length(email) <= 320),
    linkedin_url TEXT NOT NULL DEFAULT '' CHECK (linkedin_url = '' OR linkedin_url ~ '^https?://'),
    -- A slug grouping contacts (e.g. "ml-leads"), '' for none.
    segment TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_contacts_segment_slug CHECK (segment = '' OR segment ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    notes_md TEXT NOT NULL DEFAULT '' CHECK (length(notes_md) <= 20000),
    research_md TEXT NOT NULL DEFAULT '' CHECK (length(research_md) <= 20000),
    source TEXT NOT NULL
        CONSTRAINT gtm_contacts_source_known CHECK (source IN ('GTM_PROSPECT_SOURCE_APOLLO', 'GTM_PROSPECT_SOURCE_WEB', 'GTM_PROSPECT_SOURCE_PERSON', 'GTM_PROSPECT_SOURCE_IMPORT', 'GTM_PROSPECT_SOURCE_CRM')),
    source_ref TEXT NOT NULL DEFAULT '' CHECK (length(source_ref) <= 200),
    source_url TEXT NOT NULL DEFAULT '' CHECK (source_url = '' OR source_url ~ '^https?://'),
    crm_system TEXT NOT NULL DEFAULT '' CHECK (length(crm_system) <= 64),
    crm_id TEXT NOT NULL DEFAULT '' CHECK (length(crm_id) <= 200),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_contacts_named CHECK (btrim(name) <> '' OR email <> ''),
    -- Deleting the account unlinks the contact: SET NULL names account_id
    -- alone, so org_id (in the same key) is never nulled.
    CONSTRAINT gtm_contacts_account_same_org_fkey FOREIGN KEY (org_id, account_id)
        REFERENCES gtm_accounts (org_id, id) ON DELETE SET NULL (account_id),
    -- The target of the campaign rows' and items' same-org contact links.
    CONSTRAINT gtm_contacts_org_id_id_key UNIQUE (org_id, id)
);
COMMENT ON COLUMN gtm_contacts.name IS 'forge:secret';
COMMENT ON COLUMN gtm_contacts.email IS 'forge:secret';
COMMENT ON COLUMN gtm_contacts.linkedin_url IS 'forge:secret';
COMMENT ON COLUMN gtm_contacts.notes_md IS 'forge:secret';
COMMENT ON COLUMN gtm_contacts.research_md IS 'forge:secret';
-- An org holds an address once; a contact with none is keyed by id only.
CREATE UNIQUE INDEX gtm_contacts_org_id_email_key ON gtm_contacts (org_id, email) WHERE email <> '';
CREATE INDEX gtm_contacts_org_id_account_id_idx ON gtm_contacts (org_id, account_id) WHERE account_id IS NOT NULL;
CREATE INDEX gtm_contacts_org_id_source_ref_idx ON gtm_contacts (org_id, source, source_ref) WHERE source_ref <> '';
CREATE INDEX gtm_contacts_org_id_created_at_idx ON gtm_contacts (org_id, created_at DESC);

-- A contact in a campaign. status moves on its own as the campaign works
-- the contact (an email-type item for it saved: DRAFTED; sent: SENT; a reply
-- recorded: REPLIED) and by hand: an agent sets RESEARCHED, or NOT_A_FIT with
-- a reason, and never moves a contact back out of SENT, REPLIED or MEETING;
-- MEETING is a person's (the service's rules). status_reason is the last
-- word on the status (NOT_A_FIT's reason). last_item_id is the item that
-- last moved it.
CREATE TABLE gtm_campaign_contacts (
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    campaign_id TEXT NOT NULL,
    contact_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'GTM_PROSPECT_STATUS_NEW'
        CONSTRAINT gtm_campaign_contacts_status_known CHECK (status IN ('GTM_PROSPECT_STATUS_NEW', 'GTM_PROSPECT_STATUS_RESEARCHED', 'GTM_PROSPECT_STATUS_DRAFTED', 'GTM_PROSPECT_STATUS_SENT', 'GTM_PROSPECT_STATUS_REPLIED', 'GTM_PROSPECT_STATUS_MEETING', 'GTM_PROSPECT_STATUS_NOT_A_FIT')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 2000),
    last_item_id TEXT,
    -- Who last set the status (for an agent, the user it acted for) and
    -- whether a person or an agent did; an automatic move is the actor's
    -- whose save or send made it.
    status_changed_by TEXT NOT NULL CHECK (status_changed_by <> ''),
    status_changed_by_kind TEXT NOT NULL
        CONSTRAINT gtm_campaign_contacts_status_changed_by_kind_known CHECK (status_changed_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    status_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, campaign_id, contact_id),
    CONSTRAINT gtm_campaign_contacts_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_campaign_contacts_contact_same_org_fkey FOREIGN KEY (org_id, contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_campaign_contacts_last_item_same_org_fkey FOREIGN KEY (org_id, last_item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE SET NULL (last_item_id)
);
COMMENT ON COLUMN gtm_campaign_contacts.status_reason IS 'forge:secret';
CREATE INDEX gtm_campaign_contacts_org_id_contact_id_idx ON gtm_campaign_contacts (org_id, contact_id);

-- The contact an item is for. Deleting the contact unlinks the item; its
-- recipients stay as they were.
ALTER TABLE gtm_items
    ADD COLUMN contact_id TEXT,
    ADD CONSTRAINT gtm_items_contact_same_org_fkey FOREIGN KEY (org_id, contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE SET NULL (contact_id);
CREATE INDEX gtm_items_org_id_contact_id_idx ON gtm_items (org_id, contact_id) WHERE contact_id IS NOT NULL;
