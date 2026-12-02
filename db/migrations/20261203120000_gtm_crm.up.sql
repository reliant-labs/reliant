-- forge:backward-compatible — new tables only; nothing existing is read or changed

-- Migration: gtm_crm
-- Created: 2026-12-03T12:00:00Z
--
-- GTM CRM sync (GtmService ListCrmOutbox and the rest,
-- proto/reliant/v1/gtm_crm.proto). GTM is the system of action and the
-- org's CRM the record: GTM pushes what happened, through a vendor-neutral
-- outbox an agent drains with the org's CRM tools (a "CRM sync" linked
-- workflow), and never reads the CRM but on demand.
--
--   gtm_crm_outbox      one row per event to mirror in the CRM: a contact or
--                       account created or changed, an email sent to a
--                       contact, a reply, a contact moved to MEETING or
--                       NOT_A_FIT. Written in the transaction of the event
--                       it mirrors (internal/gtm/crm.go), so a rolled-back
--                       write leaves no row. payload is the event, structured
--                       and minimal (ids, addresses, subject, timestamps,
--                       status), with no email body unless the org opted in
--                       (gtm_org_settings.crm_include_bodies). Deleting the
--                       contact, account or item it is about deletes it.
--   gtm_crm_connectors  how the org's CRM is called, as data: mapping is a
--                       field template per verb (contact_upsert,
--                       account_upsert, activity_log, deal_stage) over the
--                       payload, rendered to a tool call when the outbox is
--                       read; a verb it does not map falls back to
--                       instructions_md for the agent. A person's to edit;
--                       setup_state is what the connector's setup step found
--                       and made in the CRM (its deal stages, the deals'
--                       owner), written by that step.
--                       At most one is enabled per org. Seeded lazily per org
--                       (disabled) from Go constants, as workflow templates
--                       are.
--   gtm_org_settings    the org's GTM settings: crm_include_bodies (default
--                       off) puts email bodies into the outbox payload. A
--                       person's to edit; no row is the defaults.
--
-- gtm_contacts and gtm_accounts already carry crm_system and crm_id
-- (gtm_prospects); acknowledging a synced upsert writes them back.
--
-- Tenancy and enums as in create_gtm: org_id on every row, same-org
-- composite foreign keys, enums stored as their GtmService enum value names.
-- Inert until GtmService serves them, and then only for allowlisted orgs
-- (GtmConfig). The tables are new and empty, so their indexes are built
-- here, in the transaction that creates them.
--
-- Post-deploy verification (prod): the three tables exist and are empty:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm crm tables" \
--     "SELECT (SELECT count(*) FROM gtm_crm_outbox), (SELECT count(*) FROM gtm_crm_connectors), (SELECT count(*) FROM gtm_org_settings)"
--
-- Rollback: none needed. The previous release never names these tables; they
-- stay in place, unread.

CREATE TABLE gtm_crm_connectors (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    name TEXT NOT NULL CONSTRAINT gtm_crm_connectors_name_len CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    kind TEXT NOT NULL
        CONSTRAINT gtm_crm_connectors_kind_known CHECK (kind IN ('GTM_CRM_CONNECTOR_KIND_MCP', 'GTM_CRM_CONNECTOR_KIND_INTEGRATION')),
    -- The MCP server's name as configured on the machine (its tools are
    -- mcp__<server>__<tool>), or the integration's catalog id.
    server_or_integration TEXT NOT NULL
        CONSTRAINT gtm_crm_connectors_server_slug CHECK (server_or_integration ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$'),
    -- The CRM's name as acknowledgements record it on contacts and accounts
    -- (crm_system), e.g. "attio".
    crm_system TEXT NOT NULL CONSTRAINT gtm_crm_connectors_crm_system_slug CHECK (crm_system ~ '^[a-z0-9][a-z0-9_.-]{0,63}$'),
    -- The field templates (gtm.CRMMapping), validated by the service.
    mapping JSONB NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_crm_connectors_mapping_object CHECK (jsonb_typeof(mapping) = 'object' AND octet_length(mapping::text) <= 65536),
    instructions_md TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_crm_connectors_instructions_len CHECK (char_length(instructions_md) <= 20000),
    -- What the connector's setup (the CRM sync workflow, plan_gtm_crm_setup) found and made in
    -- the CRM (gtm.CRMSetupState): the deals' owner's CRM member id, the
    -- pipeline stages' ids. Written by the setup, never by a person's edit,
    -- and no revision: it is the CRM's state, not the connector's config.
    setup_state JSONB NOT NULL DEFAULT '{}'
        CONSTRAINT gtm_crm_connectors_setup_state_object CHECK (jsonb_typeof(setup_state) = 'object' AND octet_length(setup_state::text) <= 65536),
    enabled BOOLEAN NOT NULL DEFAULT false,
    source TEXT NOT NULL DEFAULT 'GTM_CRM_CONNECTOR_SOURCE_PERSON'
        CONSTRAINT gtm_crm_connectors_source_known CHECK (source IN ('GTM_CRM_CONNECTOR_SOURCE_SEED', 'GTM_CRM_CONNECTOR_SOURCE_PERSON')),
    -- The Go constant a SEED row came from and its version; '' and 0 for a
    -- person's.
    seed_key TEXT NOT NULL DEFAULT '' CHECK (char_length(seed_key) <= 64),
    seed_version INTEGER NOT NULL DEFAULT 0 CHECK (seed_version >= 0),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    -- Who last wrote it; empty for a seeded one.
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_crm_connectors_org_id_name_key UNIQUE (org_id, name),
    CONSTRAINT gtm_crm_connectors_org_id_id_key UNIQUE (org_id, id)
);
-- At most one connector per org is the one the outbox renders with.
CREATE UNIQUE INDEX gtm_crm_connectors_org_id_enabled_key ON gtm_crm_connectors (org_id) WHERE enabled;
-- A seed is written once per org.
CREATE UNIQUE INDEX gtm_crm_connectors_org_id_seed_key_key ON gtm_crm_connectors (org_id, seed_key) WHERE seed_key <> '';

CREATE TABLE gtm_crm_outbox (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    kind TEXT NOT NULL
        CONSTRAINT gtm_crm_outbox_kind_known CHECK (kind IN ('GTM_CRM_OUTBOX_KIND_CONTACT_UPSERT', 'GTM_CRM_OUTBOX_KIND_ACCOUNT_UPSERT', 'GTM_CRM_OUTBOX_KIND_ACTIVITY_EMAIL_SENT', 'GTM_CRM_OUTBOX_KIND_ACTIVITY_REPLY', 'GTM_CRM_OUTBOX_KIND_STAGE_CHANGE')),
    contact_id TEXT,
    account_id TEXT,
    item_id TEXT,
    campaign_id TEXT,
    -- The event (gtm.CRMPayload as JSON): personal data, kept from the
    -- read-only role.
    payload JSONB NOT NULL
        CONSTRAINT gtm_crm_outbox_payload_object CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 262144),
    status TEXT NOT NULL DEFAULT 'GTM_CRM_OUTBOX_STATUS_PENDING'
        CONSTRAINT gtm_crm_outbox_status_known CHECK (status IN ('GTM_CRM_OUTBOX_STATUS_PENDING', 'GTM_CRM_OUTBOX_STATUS_DONE', 'GTM_CRM_OUTBOX_STATUS_FAILED', 'GTM_CRM_OUTBOX_STATUS_SKIPPED')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    -- The last failure or skip reason the sync gave (it may quote the CRM).
    last_error TEXT NOT NULL DEFAULT '' CHECK (char_length(last_error) <= 2000),
    -- The CRM and its record or activity id the sync acknowledged.
    crm_system TEXT NOT NULL DEFAULT '' CHECK (char_length(crm_system) <= 64),
    crm_ref TEXT NOT NULL DEFAULT '' CHECK (char_length(crm_ref) <= 200),
    -- The upsert row whose settling without a CRM id skipped this one
    -- (it waited on that record's id); retrying the upsert puts back the
    -- rows that name it. '' for none.
    skipped_by TEXT NOT NULL DEFAULT '' CHECK (char_length(skipped_by) <= 64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When it was settled (DONE, FAILED or SKIPPED); NULL while PENDING.
    done_at TIMESTAMPTZ,
    CONSTRAINT gtm_crm_outbox_done_at_settled CHECK ((status = 'GTM_CRM_OUTBOX_STATUS_PENDING') = (done_at IS NULL)),
    CONSTRAINT gtm_crm_outbox_contact_same_org_fkey FOREIGN KEY (org_id, contact_id)
        REFERENCES gtm_contacts (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_crm_outbox_account_same_org_fkey FOREIGN KEY (org_id, account_id)
        REFERENCES gtm_accounts (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_crm_outbox_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_crm_outbox_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE SET NULL (campaign_id)
);
COMMENT ON COLUMN gtm_crm_outbox.payload IS 'forge:secret';
COMMENT ON COLUMN gtm_crm_outbox.last_error IS 'forge:secret';
-- The sync reads PENDING rows oldest first.
CREATE INDEX gtm_crm_outbox_org_id_status_created_at_idx ON gtm_crm_outbox (org_id, status, created_at);
-- The cascades' lookups.
CREATE INDEX gtm_crm_outbox_org_id_contact_id_idx ON gtm_crm_outbox (org_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX gtm_crm_outbox_org_id_account_id_idx ON gtm_crm_outbox (org_id, account_id) WHERE account_id IS NOT NULL;
CREATE INDEX gtm_crm_outbox_org_id_item_id_idx ON gtm_crm_outbox (org_id, item_id) WHERE item_id IS NOT NULL;
CREATE INDEX gtm_crm_outbox_org_id_campaign_id_idx ON gtm_crm_outbox (org_id, campaign_id) WHERE campaign_id IS NOT NULL;

CREATE TABLE gtm_org_settings (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    -- Put email bodies (sent and received) into the CRM outbox payload.
    crm_include_bodies BOOLEAN NOT NULL DEFAULT false,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
