-- forge:backward-compatible — one new text column on gtm_items with a constant default (a catalog change), two NOT VALID CHECKs (validated in 20261212055252_gtm_items_sent_via_validate), and the SENT-record CHECK replaced by a weaker one; the previous release never names the column, its inserts take the default, its Gmail sends still carry a Gmail id, and it never writes a mail-app send.

-- Migration: gtm_items_sent_via
-- Created: 2026-12-11T04:59:05Z
--
-- How a SENT email went out (research/gtm/phase4/design-repo-free-gtm.md
-- §2.8, G8; build plan row 11): through the person's Gmail connection, as
-- every send has until now, or from their own mail app. A person with no
-- Gmail connection opens the approved email in their mail client (a mailto:
-- link with its recipients, subject and body), sends it there, and marks it
-- sent in GTM (MarkItemEmailSent). Reliant sends nothing on that path, so
-- there is no Gmail message id to record.
--
-- sent_via holds the GtmSendMethod value NAME: '' for an item not sent, or
-- one a release before this sent (through Gmail); GTM_SEND_METHOD_GMAIL for a
-- Gmail send; GTM_SEND_METHOD_MAIL_APP for a send the person made from their
-- own mail app.
--
-- gtm_items_sent_has_record required a Gmail message id on every SENT item.
-- It is replaced by gtm_items_sent_has_record_v2, which requires the same of
-- every SENT item except a mail-app send: when, by whom and under which
-- approved text (approval_hash) are required of all. The new CHECK is added
-- NOT VALID, so gtm_items' ACCESS EXCLUSIVE lock is held for catalog changes
-- only; every existing row satisfies it (the old CHECK, which is stricter,
-- held for all of them), and 20261212055252_gtm_items_sent_via_validate
-- validates them in its own transaction. lock_timeout bounds the wait behind
-- a long transaction, and the next deploy retries.
--
-- Post-deploy verification (prod): no mail-app send yet, and the CHECKs are
-- in place:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_items sent_via" \
--     "SELECT sent_via, count(*) FROM gtm_items GROUP BY sent_via"
--
-- Rollback: none needed. The previous release never names the column and
-- never writes a SENT item without a Gmail id; a mail-app send written by
-- this release reads there as a SENT email with no Gmail id, which its
-- in-thread follow-up refuses (the parent has no thread) as it does for a
-- send whose thread Gmail did not report.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items ADD COLUMN sent_via TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_sent_via_known
    CHECK (sent_via IN ('', 'GTM_SEND_METHOD_GMAIL', 'GTM_SEND_METHOD_MAIL_APP')) NOT VALID;
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_sent_has_record_v2 CHECK (
    status <> 'GTM_ITEM_STATUS_SENT'
    OR (sent_at IS NOT NULL AND sent_by <> '' AND approval_hash <> ''
        AND (gmail_message_id <> '' OR sent_via = 'GTM_SEND_METHOD_MAIL_APP'))) NOT VALID;
ALTER TABLE gtm_items DROP CONSTRAINT gtm_items_sent_has_record;
