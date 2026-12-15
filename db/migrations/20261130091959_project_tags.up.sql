-- forge:backward-compatible — adds a NOT NULL column whose constant default ('{}') is a catalog-only change; the previous release never names it, its inserts get the default, and its reads select named columns.

-- Migration: project_tags
-- Created: 2026-11-30T09:19:58Z
--
-- A project's tags (Project.tags, ProjectService.SetProjectTags): `key:value`
-- labels such as team:mobile or kind:site, lower case, sorted, each once. A
-- project group's tag rule selects projects by them
-- (20261130091958_project_groups).
--
-- A text[] on the row, not a tags table: every project read already carries
-- its tags with no join (Project.tags is on every list), a set is replaced
-- whole in one UPDATE, and a tag rule (an OR of tags) is the array overlap
-- `tags && rule`, which the GIN index of 20261130092000_project_tags_index
-- serves. A tags table would buy per-tag metadata no one asked for at the
-- cost of a join on every project list.
--
-- A constant default makes ADD COLUMN a catalog change (no table rewrite),
-- so ACCESS EXCLUSIVE is held for the catalog update only; lock_timeout
-- bounds the wait behind a long transaction, and the next deploy retries.
-- The shape and the 20-tag bound are the server's (SetProjectTags); no
-- CHECK is added, since validating one would scan projects under that lock.
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}';
COMMENT ON COLUMN projects.tags IS
    'key:value labels (team:mobile), lower case, sorted, each once; set by whoever may change the project. Project groups'' tag rules select by them.';
