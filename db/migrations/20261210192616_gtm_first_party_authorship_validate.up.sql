-- forge:backward-compatible — validates additive ownership checks without blocking reads or writes
-- Migration: gtm_first_party_authorship_validate
-- Created: 2026-12-10T19:26:16Z
--
-- The schema is the 330 migration(s) in this directory, applied in order (newest: 20261210182146_gtm_first_party_list_authorship.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
ALTER TABLE gtm_first_party_sources
    VALIDATE CONSTRAINT gtm_first_party_sources_updated_by_kind_known,
    VALIDATE CONSTRAINT gtm_first_party_sources_agent_fields,
    VALIDATE CONSTRAINT gtm_first_party_sources_domains_written_by_check,
    VALIDATE CONSTRAINT gtm_first_party_sources_repos_written_by_check,
    VALIDATE CONSTRAINT gtm_first_party_sources_product_names_written_by_check;

