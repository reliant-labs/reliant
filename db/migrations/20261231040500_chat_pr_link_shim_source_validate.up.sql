-- forge:backward-compatible — validates existing rows against the widened chat_pr_links source CHECK; every row already satisfied the narrower CHECK it replaced, and nothing is written.
-- Migration: chat_pr_link_shim_source_validate
-- Created: 2026-12-31T04:04:59Z
--
-- The schema is the 469 migration(s) in this directory, applied in order (newest: 20261231040459_chat_pr_link_shim_source.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Write your migration SQL below:

-- The previous migration added the widened CHECK NOT VALID. Validate it here,
-- in its own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE,
-- which blocks neither reads nor writes of chat_pr_links while it scans.
ALTER TABLE chat_pr_links VALIDATE CONSTRAINT chat_pr_links_source_check;
