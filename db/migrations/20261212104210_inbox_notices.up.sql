-- forge:backward-compatible — new table only; older releases never read or write it, and their ListInbox lists no notice

-- Migration: inbox_notices
-- Created: 2026-12-11T03:39:16Z
--
-- Inbox notices (research/gtm/phase4/design-repo-free-gtm.md §2.6, G6): a
-- stored, read-only message a workflow puts in a person's Inbox with the
-- notify tool (an invoke_tool node, or an agent's call): a weekly digest, a
-- run's result. ListInbox lists each one as an INBOX_ITEM_KIND_NOTICE item
-- until it expires; the recipient can only read it and dismiss it (the
-- Inbox's own dismissals, item id "notice:<id>"), never edit it. It is how a
-- digest reaches someone with no Slack connection.
--
-- Every other Inbox item is derived from run state; a notice is the one kind
-- that is stored, because nothing else holds its text.
--
-- user_id is the recipient. Today the notify tool sends only to the run's
-- owner, so sender_user_id equals user_id; it is its own column so that a
-- notice to another member of the run's org can be added without a schema
-- change. org_id is the org of the run that sent it (NULL for a run of no
-- org), what ListInbox's org scope and authz decide the item by. org_id has
-- no foreign key (orgs live in control-plane); chat_id has none either, so a
-- notice outlives the run that sent it until it expires.
--
-- dedupe_key, when set, makes a resend of the same notice (a retried node, a
-- workflow that names one per week) a no-op: one row per recipient and key.
--
-- Retention: expires_at is set by the writer (30 days by default, 90 at
-- most), and ListInbox lists no expired row. Rows are small and few (a
-- workflow writes one per run, at most notify's per-run cap); a sweep of
-- expired rows can come later without a schema change.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify inbox_notices" "SELECT count(*) FROM inbox_notices"
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE inbox_notices (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    -- The recipient (users.id).
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    -- Whose run sent it (users.id): the run's owner.
    sender_user_id TEXT NOT NULL CHECK (sender_user_id <> ''),
    -- The sending run's org, NULL for a run of no org.
    org_id TEXT CHECK (org_id <> ''),
    -- The sending run: its chat (the thread that called notify), its root
    -- run, project and workflow, so the item can open the run.
    chat_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    project_id TEXT NOT NULL DEFAULT '',
    workflow_name TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL CHECK (title <> '' AND length(title) <= 200),
    -- Markdown, rendered by the client with raw HTML escaped.
    body_md TEXT NOT NULL DEFAULT '' CHECK (length(body_md) <= 40000),
    -- An optional link: an https URL or a path in the app ("/gtm/...").
    link TEXT NOT NULL DEFAULT '' CHECK (link = '' OR (length(link) <= 2048 AND (link ~ '^https://' OR link ~ '^/[^/]'))),
    dedupe_key TEXT NOT NULL DEFAULT '' CHECK (length(dedupe_key) <= 200),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    CHECK (expires_at > created_at)
);

-- ListInbox reads a recipient's live notices, newest first.
CREATE INDEX inbox_notices_user_created_idx ON inbox_notices (user_id, created_at DESC);

-- notify's per-run cap counts a run's notices.
CREATE INDEX inbox_notices_run_idx ON inbox_notices (run_id) WHERE run_id <> '';

-- One notice per recipient and dedupe key.
CREATE UNIQUE INDEX inbox_notices_dedupe_key ON inbox_notices (user_id, dedupe_key) WHERE dedupe_key <> '';
