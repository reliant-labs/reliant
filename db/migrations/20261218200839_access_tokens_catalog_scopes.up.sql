-- forge:backward-compatible — widens the allowed scopes to the pinned forge's AllScopes; all previously accepted rows remain valid.

-- Migration: access_tokens_catalog_scopes
-- Created: 2026-12-18T20:08:39Z
--
-- The schema is the 402 migration(s) in this directory, applied in order (newest: 20261218080201_access_tokens_scopes_closed_set_validate.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Replace the closed set atomically without scanning rows under the catalog lock.
-- The separate validation migration scans existing rows with a weaker lock.
ALTER TABLE access_tokens
    DROP CONSTRAINT access_tokens_scopes,
    ADD CONSTRAINT access_tokens_scopes CHECK (
        cardinality(scopes) > 0
        AND scopes <@ ARRAY[
            'deploy:read',
            'deploy:write',
            'deploy:config:read',
            'billing:read',
            'cluster:manage',
            'token:read',
            'token:write',
            'reliant:api',
            'daemon:connect',
            'llm:invoke',
            'proxy:port',
            'mcp:connector',
            'mcp:oauth',
            'daemon:resume',
            'daemon:manage',
            'secret:read',
            'secret:write',
            'domain:read',
            'domain:write',
            'identity:read',
            'identity:manage',
            'obs:read',
            'obs:triage',
            'obs:write',
            'db:query',
            'storage:read',
            'runs:start',
            'runs:read',
            'runs:control',
            'triggers:fire',
            'triggers:manage',
            'inbox:read',
            'inbox:manage',
            'approvals:decide',
            'questions:answer',
            'sourcemaps:write',
            'changes:write',
            'changes:launch',
            'vuln:read',
            'tests:read',
            'tests:write',
            'mcp:forge',
            'changes:read',
            'sbom:write',
            'connections:manage',
            'runbooks:read',
            'runbooks:write',
            'runbooks:review',
            'obs:content:read',
            'ml:ledger',
            'secret:use',
            'ml:remediate',
            'status:write',
            'status:publish',
            'events:read',
            'admin:read',
            'admin:invoke'
        ]::text[]
    ) NOT VALID;
COMMENT ON CONSTRAINT access_tokens_scopes ON access_tokens IS
    'forge:closed-set accesstoken.AllScopes';

