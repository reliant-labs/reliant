-- This project requires every migration to declare whether the previous release keeps working on
-- the schema it leaves (database.migration_safety.require_compat_declaration). Replace this block with ONE of:
--   -- forge:backward-compatible — <why the previous release keeps working on this schema>
--   -- forge:breaks-rollback <why, deliberately, it does not>

-- Migration: webhook_redelivery_dispatch
-- Created: 2026-12-15T13:48:25Z
--
-- The schema is the 375 migration(s) in this directory, applied in order (newest: 20261215215850_projects_kind_check_validate.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- forge:backward-compatible — additive intent; existing workflows use generation zero.
ALTER TABLE webhook_deliveries
    ADD COLUMN dispatch_generation bigint NOT NULL DEFAULT 0,
    ADD COLUMN dispatch_pending boolean NOT NULL DEFAULT false;

