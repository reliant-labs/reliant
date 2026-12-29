-- forge:backward-compatible — widens access_tokens_scopes with 'reliant:mobile:read'; every scope accepted by the previous release remains valid.

-- Migration: access_tokens_mobile_read_scope
-- Created: 2026-12-29T07:03:17Z
--
-- The schema is the 459 migration(s) in this directory, applied in order (newest: 20261227022529_tool_calls_process_followed_statistics.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Keep the closed set in sync with the pinned forge catalog. DROP and ADD
-- share one lock; NOT VALID avoids a table scan under ACCESS EXCLUSIVE.
-- The next migration validates existing rows under a weaker lock.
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
            'admin:invoke',
            'reliant:mobile:read'
        ]::text[]
    ) NOT VALID;
COMMENT ON CONSTRAINT access_tokens_scopes ON access_tokens IS
    'forge:closed-set accesstoken.AllScopes';

