-- forge:backward-compatible — two new tables; the previous release never reads them.
-- Migration: connection_grants
--
-- connection_grants says which principal may use a grants-mode connection.
-- A workflow principal is bound to one definition digest, so an edited
-- workflow needs a new grant; there is one live grant per principal.
-- connection_grant_requests is the queue an admin approves from.
CREATE TABLE connection_grants (
    id text PRIMARY KEY,
    connection_id text NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    principal_kind text NOT NULL,
    workflow_source text,
    workflow_id text,
    project_id text,
    path text,
    definition_digest text,
    granted_by text NOT NULL,
    request_id text,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    revoked_by text,
    CONSTRAINT connection_grants_kind_check CHECK (principal_kind IN ('workflow', 'attended_agent')),
    CONSTRAINT connection_grants_principal_check CHECK (
        (principal_kind = 'attended_agent'
            AND workflow_source IS NULL AND workflow_id IS NULL AND project_id IS NULL
            AND path IS NULL AND definition_digest IS NULL)
        OR (principal_kind = 'workflow' AND coalesce(workflow_source, '') = 'account'
            AND coalesce(workflow_id, '') <> '' AND project_id IS NULL AND path IS NULL
            AND coalesce(definition_digest, '') <> '')
        OR (principal_kind = 'workflow' AND coalesce(workflow_source, '') = 'project'
            AND coalesce(project_id, '') <> '' AND coalesce(path, '') <> '' AND workflow_id IS NULL
            AND coalesce(definition_digest, '') <> '')
    ),
    CONSTRAINT connection_grants_revoked_check CHECK ((revoked_at IS NULL) = (revoked_by IS NULL))
);

-- One live grant per (connection, principal). The digest is not part of the
-- key: approving a new version replaces the old grant.
CREATE UNIQUE INDEX connection_grants_live ON connection_grants (
    connection_id, principal_kind,
    coalesce(workflow_source, ''), coalesce(workflow_id, ''), coalesce(project_id, ''), coalesce(path, '')
) WHERE revoked_at IS NULL;

-- A connection's grants, newest first.
CREATE INDEX connection_grants_conn_created ON connection_grants (connection_id, created_at DESC);

CREATE TABLE connection_grant_requests (
    id text PRIMARY KEY,
    connection_id text NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    workflow_source text NOT NULL,
    workflow_id text,
    project_id text,
    path text,
    definition_digest text NOT NULL,
    requested_by text NOT NULL,
    run_id text,
    status text NOT NULL DEFAULT 'pending',
    decided_by text,
    decided_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT connection_grant_requests_status_check CHECK (status IN ('pending', 'approved', 'denied', 'stale')),
    CONSTRAINT connection_grant_requests_principal_check CHECK (
        (workflow_source = 'account'
            AND coalesce(workflow_id, '') <> '' AND project_id IS NULL AND path IS NULL)
        OR (workflow_source = 'project'
            AND coalesce(project_id, '') <> '' AND coalesce(path, '') <> '' AND workflow_id IS NULL)
    ),
    CONSTRAINT connection_grant_requests_digest_check CHECK (definition_digest <> ''),
    CONSTRAINT connection_grant_requests_decided_check CHECK ((status = 'pending') = (decided_at IS NULL))
);

-- One pending request per (connection, principal, digest), so a workflow that
-- fails on every run files one request, not one per run.
CREATE UNIQUE INDEX connection_grant_requests_pending ON connection_grant_requests (
    connection_id, workflow_source,
    coalesce(workflow_id, ''), coalesce(project_id, ''), coalesce(path, ''), definition_digest
) WHERE status = 'pending';

-- A connection's requests, newest first.
CREATE INDEX connection_grant_requests_conn_created ON connection_grant_requests (connection_id, created_at DESC);
