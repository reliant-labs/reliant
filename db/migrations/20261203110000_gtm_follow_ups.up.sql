-- forge:backward-compatible — four new nullable or defaulted columns on gtm_items and NOT VALID constraints on them (validated in 20261203110002_gtm_follow_ups_validate); the previous release never names any of them, its inserts get the defaults, and its reads select named columns.

-- Migration: gtm_follow_ups
-- Created: 2026-12-03T11:00:00Z
--
-- Follow-ups in thread (the plan's N8, internal/gtm/followups.go), and the
-- blog publisher's pull request:
--
--   follow_up_of_item_id  the email this one follows up (an item of the same
--                         org); NULL for none. Deleting it unlinks the
--                         follow-up (SET NULL).
--   follow_up_after_days  how many days after that email is sent this one
--                         falls due (1..60). Its scheduled_at is set from
--                         the first email's sent_at in the send's
--                         transaction (or on save once that is sent).
--   in_thread             whether it goes out as a reply in the first
--                         email's Gmail thread ("Re: <subject>", In-Reply-To
--                         its newest message); true by default.
--   publish_pr_url        the pull request a blog publisher opened for the
--                         item on the site repo (http or https); NULL for
--                         none.
--
-- A follow-up always has its days; the days stay on a row whose first email
-- was deleted (the key's SET NULL clears the link only), which reads as no
-- follow-up. Only an email-type item follows one up, never itself.
--
-- Every column is nullable with no default or has a constant one, so ADD
-- COLUMN is a catalog change, not a rewrite. The foreign key and the CHECKs
-- are added NOT VALID, so the ACCESS EXCLUSIVE lock is held for the catalog
-- change only, never for a scan of gtm_items;
-- 20261203110002_gtm_follow_ups_validate validates the existing rows (all
-- NULL or the default, which every constraint admits) in its own
-- transaction, after 20261203110001_gtm_follow_ups_index builds the
-- follow-ups index concurrently. lock_timeout bounds the wait behind a long
-- transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): the columns are there and unused yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm follow-ups" \
--     "SELECT count(*) FILTER (WHERE follow_up_of_item_id IS NOT NULL), count(*) FILTER (WHERE NOT in_thread), count(*) FILTER (WHERE publish_pr_url IS NOT NULL) FROM gtm_items"
--
-- Rollback: none needed. The previous release never names the columns;
-- they stay in place, unread.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items
    ADD COLUMN follow_up_of_item_id TEXT,
    ADD COLUMN follow_up_after_days SMALLINT,
    ADD COLUMN in_thread BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN publish_pr_url TEXT;

ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_follow_up_same_org_fkey
    FOREIGN KEY (org_id, follow_up_of_item_id) REFERENCES gtm_items (org_id, id)
    ON DELETE SET NULL (follow_up_of_item_id) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_follow_up_has_days
    CHECK (follow_up_of_item_id IS NULL OR follow_up_after_days IS NOT NULL) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_follow_up_after_days_range
    CHECK (follow_up_after_days BETWEEN 1 AND 60) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_follow_up_not_self
    CHECK (follow_up_of_item_id <> id) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_follow_up_is_email
    CHECK (follow_up_of_item_id IS NULL OR format IN ('GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH')) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_publish_pr_url_http
    CHECK (publish_pr_url ~ '^https?://' AND length(publish_pr_url) <= 2048) NOT VALID;
-- The index on follow_up_of_item_id is built concurrently in its own
-- migration, 20261203110001_gtm_follow_ups_index.
