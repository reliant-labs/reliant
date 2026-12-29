-- forge:backward-compatible — validates the widened CHECK without changing which scopes are accepted.

-- Migration: access_tokens_mobile_read_scope_validate
-- Created: 2026-12-29T07:03:18Z
--
-- The schema is the 460 migration(s) in this directory, applied in order (newest: 20261229070317_access_tokens_mobile_read_scope.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Validate separately so the scan does not hold the replacement's exclusive lock.
ALTER TABLE access_tokens VALIDATE CONSTRAINT access_tokens_scopes;

