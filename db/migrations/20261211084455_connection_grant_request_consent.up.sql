-- forge:backward-compatible — Add optional owner consent without changing request attribution or existing reads
-- Migration: connection_grant_request_consent
-- Created: 2026-12-11T08:44:55Z
--
-- The schema is the 337 migration(s) in this directory, applied in order (newest: 20261210221822_pending_input_gates_skip_informational.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
ALTER TABLE connection_grant_requests ADD COLUMN owner_consent_by text;

