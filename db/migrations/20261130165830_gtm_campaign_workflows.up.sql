-- forge:backward-compatible — new tables only; nothing existing is read or changed

-- Migration: gtm_campaign_workflows
-- Created: 2026-11-30T16:58:30Z
--
-- GTM linked workflows (GtmService ListCampaignWorkflows and the rest,
-- proto/reliant/v1/gtm_workflows.proto):
--
--   - gtm_campaign_workflows links a campaign to the user workflows that work
--     for it (a prospect finder, a drafter, a reply watcher, ...). A workflow
--     is a workflow_drafts row of another domain, so workflow_id is a
--     reference, not a foreign key: the service checks at link time that the
--     caller may read it and that it belongs to the campaign's org (assigning
--     the org to a workflow that has none). One workflow may link several
--     campaigns, and a campaign several workflows, each at most once.
--   - gtm_workflow_templates holds the org's workflow templates: the YAML an
--     agent tailors into a linked workflow. They are runtime data, seeded
--     lazily per org from Go constants (internal/gtm/workflow_templates.go)
--     and edited by a person. A seeded row a person never edited (source
--     SEED) is refreshed when its Go constant's seed_version rises.
--
-- Tenancy and enums as in create_gtm: org_id on every row, a same-org
-- composite foreign key to the campaign, purposes stored as their GtmService
-- enum value names. Inert until GtmService serves them, and then only for
-- allowlisted orgs (GtmConfig).
--
-- The tables are new and empty, so their indexes are built here, in the
-- transaction that creates them.
--
-- Post-deploy verification (prod): both tables exist and are empty:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm workflow tables" \
--     "SELECT (SELECT count(*) FROM gtm_campaign_workflows), (SELECT count(*) FROM gtm_workflow_templates)"
--
-- Rollback: none needed. The previous release never names these tables; they
-- stay in place, unread.

CREATE TABLE gtm_campaign_workflows (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    campaign_id TEXT NOT NULL,
    -- The workflow_drafts id: no foreign key across domains.
    workflow_id TEXT NOT NULL CHECK (workflow_id <> ''),
    -- The workflow's owner when it was linked (a workflow's owner never
    -- changes): whose runs and activations it has.
    workflow_owner_id TEXT NOT NULL CHECK (workflow_owner_id <> ''),
    purpose TEXT NOT NULL
        CONSTRAINT gtm_campaign_workflows_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER')),
    label TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_campaign_workflows_label_len CHECK (char_length(label) <= 100),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_campaign_workflows_campaign_same_org_fkey FOREIGN KEY (org_id, campaign_id)
        REFERENCES gtm_campaigns (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_campaign_workflows_org_id_campaign_id_workflow_id_key UNIQUE (org_id, campaign_id, workflow_id),
    CONSTRAINT gtm_campaign_workflows_org_id_id_key UNIQUE (org_id, id)
);
-- Which campaigns a workflow works for.
CREATE INDEX gtm_campaign_workflows_org_id_workflow_id_idx ON gtm_campaign_workflows (org_id, workflow_id);

CREATE TABLE gtm_workflow_templates (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    key TEXT NOT NULL CONSTRAINT gtm_workflow_templates_key_slug CHECK (key ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    name TEXT NOT NULL CHECK (btrim(name) <> ''),
    purpose TEXT NOT NULL
        CONSTRAINT gtm_workflow_templates_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER')),
    description_md TEXT NOT NULL DEFAULT '',
    -- The workflow YAML an agent tailors (create_workflow's content).
    definition TEXT NOT NULL CONSTRAINT gtm_workflow_templates_definition_len CHECK (btrim(definition) <> '' AND octet_length(definition) <= 65536),
    source TEXT NOT NULL DEFAULT 'GTM_WORKFLOW_TEMPLATE_SOURCE_PERSON'
        CHECK (source IN ('GTM_WORKFLOW_TEMPLATE_SOURCE_SEED', 'GTM_WORKFLOW_TEMPLATE_SOURCE_PERSON')),
    -- The workflow calls MCP tools (Apollo, a CRM), which only a run on a
    -- machine can reach: it must be enabled on a machine or pool, never
    -- no_machine.
    needs_mcp BOOLEAN NOT NULL DEFAULT false,
    -- A run needs a machine: for MCP, or for what is on the machine (a
    -- checkout of the site repository, say). MCP implies it.
    needs_machine BOOLEAN NOT NULL DEFAULT false,
    -- The machine pool a person enables it on (a machine_pools id, set by a
    -- person; '' for none chosen). A reference, not a foreign key: the pool
    -- is checked when the workflow is enabled, not here.
    default_machine_pool_id TEXT NOT NULL DEFAULT '' CONSTRAINT gtm_workflow_templates_pool_len CHECK (char_length(default_machine_pool_id) <= 200),
    -- The Go constant's version a SEED row was written from; 0 for a
    -- person's.
    seed_version INTEGER NOT NULL DEFAULT 0 CHECK (seed_version >= 0),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    -- Who last wrote it; empty for a seeded one.
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_workflow_templates_mcp_needs_machine CHECK (NOT needs_mcp OR needs_machine),
    CONSTRAINT gtm_workflow_templates_org_id_key_key UNIQUE (org_id, key),
    CONSTRAINT gtm_workflow_templates_org_id_id_key UNIQUE (org_id, id)
);
