-- forge:backward-compatible — new nullable or defaulted columns only; nothing existing is read or changed

-- Migration: gtm_send_as_alias
-- Created: 2026-12-01T16:31:51Z
--
-- GTM emails sent from a Gmail "send mail as" alias (the plan's N0): a
-- channel names the alias its emails go out as, an auto-send rule binds the
-- alias it may send as (empty: the primary address only, never an alias),
-- and an item and an auto-send audit row record the address it went out
-- from. Every column is new and nullable or defaulted, so the previous
-- release, which never names them, reads and writes these tables unchanged.
--
-- Post-deploy verification (prod): the columns exist and nothing names an
-- alias yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm send-as alias columns" \
--     "SELECT (SELECT count(*) FROM gtm_channels WHERE from_address IS NOT NULL), (SELECT count(*) FROM gtm_items WHERE sent_from <> '')"
--
-- Rollback: none needed. The previous release never names these columns.

-- The alias an INTEGRATED gmail channel's emails go out as: a lower-cased
-- bare address the mailbox may send as (the send itself checks it against
-- Gmail's live sendAs list). NULL is the mailbox's primary address. Only a
-- person sets it, like the channel's other integration fields.
ALTER TABLE gtm_channels ADD COLUMN from_address TEXT
    CONSTRAINT gtm_channels_from_address_lower CHECK (from_address IS NULL OR (from_address <> '' AND from_address = lower(from_address)));
ALTER TABLE gtm_channels ADD CONSTRAINT gtm_channels_from_address_gmail_only
    CHECK (from_address IS NULL OR (mode = 'GTM_CHANNEL_MODE_INTEGRATED' AND integration_kind = 'gmail'));

-- An EMAIL_SEND rule covers a send only when the send's From is this
-- address: '' is the primary address only, never "any alias".
ALTER TABLE gtm_auto_rules ADD COLUMN from_address TEXT NOT NULL DEFAULT ''
    CONSTRAINT gtm_auto_rules_from_address_lower CHECK (from_address = lower(from_address));
ALTER TABLE gtm_auto_rules ADD CONSTRAINT gtm_auto_rules_approve_no_from_address
    CHECK (kind <> 'GTM_AUTO_RULE_KIND_ITEM_APPROVE' OR from_address = '');

-- Why the system switched an EMAIL_SEND rule off, when it did: Gmail sent
-- an email the rule covered (paused_item_id) from another address than the
-- rule's alias. Set together with enabled = false; '' and NULL when the
-- rule was never paused by the system, and cleared when a person turns the
-- rule back on. (Not tied to enabled by a CHECK: the previous release turns
-- a rule on without naming these columns.)
ALTER TABLE gtm_auto_rules ADD COLUMN paused_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_auto_rules ADD COLUMN paused_item_id TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_auto_rules ADD COLUMN paused_at TIMESTAMPTZ;
ALTER TABLE gtm_auto_rules ADD CONSTRAINT gtm_auto_rules_paused_together
    CHECK ((paused_reason = '') = (paused_at IS NULL));

-- The address an email went out from as Gmail recorded it (read back after
-- the send), and a note when that is not the alias the send asked for
-- (Gmail rewrote the From to the primary address). '' before the send.
ALTER TABLE gtm_items ADD COLUMN sent_from TEXT NOT NULL DEFAULT '';
ALTER TABLE gtm_items ADD COLUMN sent_note TEXT NOT NULL DEFAULT '';

-- The alias an auto-send asked to go out as ('' for the primary address).
ALTER TABLE gtm_auto_actions ADD COLUMN from_address TEXT NOT NULL DEFAULT '';
