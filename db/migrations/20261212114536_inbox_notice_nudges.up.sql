-- forge:backward-compatible — new table only; the previous release never names it.

-- Migration: inbox_notice_nudges
-- Created: 2026-12-11T10:41:21Z
--
-- The daily email nudge about unread Inbox notices
-- (research/gtm/phase4/design-repo-free-gtm.md §2.6 D, decision D8): one row
-- per member, org and UTC day the worker asked control-plane to nudge them
-- (OrgNotifyInternalService.NotifyMemberUnreadNotices), with what it answered.
-- The worker's sweep asks at most once per member, org and day, and only when
-- a notice arrived unread since the last ask, so a notice nobody opens is
-- mentioned once, not every day until it expires. Control-plane renders the
-- email (a count and a link, never a notice's text), holds each member's
-- opt-out and deduplicates on its own side too.
--
--   user_id   the member (users.id), the notices' recipient
--   org_id    the notices' org (control-plane's organizations.id); notices of
--             no org are never nudged about
--   day       the UTC day of the ask
--   unread    how many unread notices the ask named
--   outcome   what control-plane answered: sent, deduplicated, opted_out,
--             not_a_member, suppressed, or unsupported (a control plane
--             without the rpc: asked again the next day)
--
-- Rows are small and one per member and day at most; nothing reads rows
-- older than the newest per member and org, and a sweep of old rows can come
-- later without a schema change.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify inbox_notice_nudges" "SELECT count(*) FROM inbox_notice_nudges"
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE inbox_notice_nudges (
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    day DATE NOT NULL,
    unread INTEGER NOT NULL CHECK (unread > 0),
    outcome TEXT NOT NULL CHECK (outcome IN ('sent', 'deduplicated', 'opted_out', 'not_a_member', 'suppressed', 'unsupported')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, org_id, day)
);
