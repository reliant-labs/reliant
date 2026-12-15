-- forge:backward-compatible — adds one NOT NULL column with a constant default to projects; the previous release never names it, and its inserts get false, which is what every project it can create is.

-- Migration: project_no_checkout
-- Created: 2026-12-11T05:18:28Z
--
-- projects.no_checkout marks a project that lives only in Reliant: no
-- machine, no folder, no repository (CreateProjectRequest.no_checkout). Its
-- chats and runs run with no machine, and the connect-time folder heal and
-- checkout reconcile skip it, so connecting a machine never makes a folder at
-- its path. Fixed at creation.
--
-- A constant default makes the ADD COLUMN a catalog change, with no rewrite.
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects
    ADD COLUMN no_checkout BOOLEAN NOT NULL DEFAULT false;
