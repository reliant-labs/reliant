-- forge:backward-compatible — four new tables that the previous release never names; nothing it reads or writes changes.

-- Migration: published_workflow_catalog
-- Created: 2026-12-02T06:23:13Z
--
-- The published workflow catalog (#1829 stage 3a; Reliant Engine,
-- dev-docs/design/reliant-engine.md §3.6 and §8.2): an organization publishes
-- a workflow by API as a bundle (the root workflow, the child workflows it
-- references and the presets it applies), and each publish is a new,
-- immutable version. A run started from the catalog is pinned to one version
-- (the catalog pin "published:<version id>", read by db.Repo.
-- GetPinnedProjectCatalog), so it loads its root, children and presets from
-- that bundle for its whole life: no machine's synced files and no catalog
-- snapshot are involved, and a newer version never changes a run in flight.
--
-- published_workflows is one row per (org, name): the name a run starts by,
-- and the next version number. published_workflow_versions holds each
-- version's bundle as the config.StoredWorkflow / config.StoredPreset JSON
-- arrays the run-time resolver already reads (workflowsource), with the
-- bundle's content hash. A version is never updated except to deprecate it.
-- published_workflow_labels points a promote label ("prod") at one version;
-- moving a label is the only way a ref's meaning changes.
-- published_workflow_publish_keys records which version each keyed publish
-- returned, whether it created that version or found the newest one already
-- held its content, so a retry of either returns the same version.
--
-- Keyed by org with no foreign key to orgs (they live in the control plane).
-- All four tables are new; their only indexes are their keys.

CREATE TABLE published_workflows (
    org_id text NOT NULL,
    name text NOT NULL,
    -- The newest version published; the next is latest_version + 1.
    latest_version integer NOT NULL DEFAULT 0,
    created_by text NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT published_workflows_pkey PRIMARY KEY (org_id, name),
    CONSTRAINT published_workflows_org_id_check CHECK (org_id <> ''),
    CONSTRAINT published_workflows_name_check CHECK (name <> ''),
    CONSTRAINT published_workflows_latest_version_check CHECK (latest_version >= 0)
);
COMMENT ON TABLE published_workflows IS
    'Published workflow catalog (Reliant Engine): one row per (org, name), the name a run starts by.';

CREATE TABLE published_workflow_versions (
    -- The version's id: the catalog pin is "published:<id>".
    id text NOT NULL,
    org_id text NOT NULL,
    name text NOT NULL,
    version integer NOT NULL,
    -- sha256 (hex) of the bundle's workflows and presets
    -- (workflowcatalog.BundleHash).
    bundle_hash text NOT NULL,
    -- config.StoredWorkflow JSON array: the root and its child workflows.
    workflows_json text NOT NULL,
    -- config.StoredPreset JSON array; NULL for none.
    presets_json text,
    -- What a run of it needs a machine for (shell runs, worktrees, ...), as
    -- a JSON array of reasons; NULL when it can run with no machine.
    machine_requirements_json text,
    size_bytes integer NOT NULL,
    description text,
    -- The idempotency key of the publish that created this version, as a
    -- record; replays are matched by published_workflow_publish_keys.
    idempotency_key text,
    published_by text NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- A deprecated version still runs when named or labelled, and every run
    -- pinned to it keeps running; a bare name no longer resolves to it.
    deprecated_at timestamp with time zone,
    deprecated_by text,
    deprecation_reason text,
    CONSTRAINT published_workflow_versions_pkey PRIMARY KEY (id),
    CONSTRAINT published_workflow_versions_version_key UNIQUE (org_id, name, version),
    CONSTRAINT published_workflow_versions_workflow_fkey FOREIGN KEY (org_id, name)
        REFERENCES published_workflows (org_id, name) ON DELETE CASCADE,
    CONSTRAINT published_workflow_versions_version_check CHECK (version >= 1),
    CONSTRAINT published_workflow_versions_size_check CHECK (size_bytes >= 0)
);
COMMENT ON TABLE published_workflow_versions IS
    'Immutable versions of a published workflow (Reliant Engine): each holds its bundle of workflows and presets.';

COMMENT ON COLUMN published_workflow_versions.bundle_hash IS
    'forge:readable a sha256 of the published bundle''s files, a content address; not a credential';

CREATE TABLE published_workflow_publish_keys (
    org_id text NOT NULL,
    idempotency_key text NOT NULL,
    -- The version the keyed publish returned: created by it, or the newest
    -- version, which already held exactly its content.
    version_id text NOT NULL REFERENCES published_workflow_versions (id) ON DELETE CASCADE,
    -- When the key was used; a replay within IdempotencyWindow of it returns
    -- version_id, and a use after the window takes the key over.
    created_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT published_workflow_publish_keys_pkey PRIMARY KEY (org_id, idempotency_key),
    CONSTRAINT published_workflow_publish_keys_key_check CHECK (idempotency_key <> '')
);
COMMENT ON TABLE published_workflow_publish_keys IS
    'Idempotency keys of workflow catalog publishes: the version each returned, so a retry returns it too.';

CREATE TABLE published_workflow_labels (
    org_id text NOT NULL,
    name text NOT NULL,
    label text NOT NULL,
    version integer NOT NULL,
    updated_by text NOT NULL,
    updated_at timestamp with time zone NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT published_workflow_labels_pkey PRIMARY KEY (org_id, name, label),
    CONSTRAINT published_workflow_labels_version_fkey FOREIGN KEY (org_id, name, version)
        REFERENCES published_workflow_versions (org_id, name, version) ON DELETE CASCADE,
    CONSTRAINT published_workflow_labels_label_check CHECK (label <> '')
);
COMMENT ON TABLE published_workflow_labels IS
    'Promote labels of the published workflow catalog: name@label resolves to the version a label points at.';
