-- forge:backward-compatible — widens the chat_pr_links source CHECK by one value, 'shim'; every row the previous release wrote still satisfies it, and that release, which reads any source but head_ref as explicit, at most skips inferring another chat's link to a pull request a 'shim' row names.
-- Migration: chat_pr_link_shim_source
-- Created: 2026-12-31T04:04:59Z
--
-- The schema is the 468 migration(s) in this directory, applied in order (newest: 20261230225931_access_tokens_scopes_closed_set_validate.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- Write your migration SQL below:

-- A pull request opened with `gh pr create` in a chat's shell is linked with
-- source 'shim': the machine's own, unverified report (core.ChatPRLinkShim).
--
-- DROP and ADD are one ALTER TABLE: one lock, and no instant without the
-- constraint. The CHECK is added NOT VALID, so the ACCESS EXCLUSIVE lock is
-- held for the catalog change alone, not for a scan of the table; new and
-- updated rows are checked from this commit on. The next migration validates
-- the existing rows.
ALTER TABLE chat_pr_links
    DROP CONSTRAINT chat_pr_links_source_check,
    ADD CONSTRAINT chat_pr_links_source_check CHECK (
        source IN ('worktree_pr', 'integration', 'shim', 'head_ref')
    ) NOT VALID;
