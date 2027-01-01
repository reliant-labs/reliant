-- forge:backward-compatible — widens the project_hosted_apps linked_by CHECK by one value, 'person'; every row the previous release wrote still satisfies it, and that release, which compares linked_by with no value it does not know, treats a 'person' row as any other link.
-- Migration: project_hosted_apps_linked_by_person
-- Created: 2027-01-01T11:46:26Z
--
-- The schema is the 475 migration(s) in this directory, applied in order (newest: 20270101013500_chats_history_unattended.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Write your migration SQL below:


-- A person gave the app to the project (store.AppLinkedByPerson, written by
-- ProjectService.SetAppProject).
--
-- DROP and ADD are one ALTER TABLE: one lock, and no instant without the
-- constraint. The CHECK is added NOT VALID, so the ACCESS EXCLUSIVE lock is
-- held for the catalog change alone, not for a scan of the table; new and
-- updated rows are checked from this commit on. The next migration validates
-- the existing rows.
ALTER TABLE project_hosted_apps
    DROP CONSTRAINT project_hosted_apps_linked_by_check,
    ADD CONSTRAINT project_hosted_apps_linked_by_check CHECK (
        linked_by IN ('checkout', 'remote', 'name', 'created', 'person')
    ) NOT VALID;
