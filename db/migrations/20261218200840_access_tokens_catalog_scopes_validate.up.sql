-- forge:backward-compatible — validates the widened scope set without changing which rows the previous release can write.

-- Migration: access_tokens_catalog_scopes_validate
-- Created: 2026-12-18T20:08:40Z
--
-- The schema is the 403 migration(s) in this directory, applied in order (newest: 20261218200839_access_tokens_catalog_scopes.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Validate separately so the table scan does not hold the replacement's
-- ACCESS EXCLUSIVE lock.
ALTER TABLE access_tokens VALIDATE CONSTRAINT access_tokens_scopes;

