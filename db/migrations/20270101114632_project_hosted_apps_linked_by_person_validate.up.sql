-- forge:backward-compatible — validates existing rows against the widened project_hosted_apps linked_by CHECK; every row already satisfied the narrower CHECK it replaced, and nothing is written.
-- Migration: project_hosted_apps_linked_by_person_validate
-- Created: 2027-01-01T11:46:32Z
--
-- The schema is the 476 migration(s) in this directory, applied in order (newest: 20270101114626_project_hosted_apps_linked_by_person.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Write your migration SQL below:


-- The previous migration added the widened CHECK NOT VALID. Validate it here,
-- in its own transaction: VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE,
-- which blocks neither reads nor writes of project_hosted_apps while it scans.
ALTER TABLE project_hosted_apps VALIDATE CONSTRAINT project_hosted_apps_linked_by_check;
