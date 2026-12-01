-- forge:backward-compatible — new defaulted or nullable columns and a new table only; nothing existing is read or changed

-- Migration: gtm_threads
-- Created: 2026-12-01T16:52:30Z
--
-- GTM email threads (the plan's N1): a sent email's Gmail thread, the stored
-- copy of the thread's messages, and whether it waits on a reply from us.
-- The send records the thread id and its own OUTBOUND message in the SENT
-- transaction; the sender's "Check for replies" (GetItemThread refresh)
-- reads the thread from Gmail and adds what is new. Every column on
-- gtm_items is new and defaulted or nullable, and the table is new, so the
-- previous release, which never names them, reads and writes gtm_items
-- unchanged (its SENT record leaves gmail_thread_id '', which a later view
-- backfills).
--
-- Post-deploy verification (prod): the columns and the table exist:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm thread columns" \
--     "SELECT (SELECT count(*) FROM gtm_items WHERE gmail_thread_id <> ''), (SELECT count(*) FROM gtm_email_messages)"
--
-- Rollback: none needed. The previous release never names these.

-- The Gmail thread a SENT email went out in ('' before the send, and for an
-- item sent by a release that did not record it, until a view backfills it).
ALTER TABLE gtm_items ADD COLUMN gmail_thread_id TEXT NOT NULL DEFAULT '';
-- The Gmail connection the send went out on (the one the approver pinned
-- it to), written when the send is held and kept with SENT: a refresh
-- reads the thread through it, whatever the channel names now. '' for a
-- send that named none, and for an item sent by a release that did not
-- record it (a refresh then falls back to the channel's connection).
ALTER TABLE gtm_items ADD COLUMN gmail_connection_id TEXT NOT NULL DEFAULT '';
-- Whether the thread waits on us: its newest reply (not an auto-reply) is
-- newer than our newest message and than a person's "no response needed".
-- Recomputed from gtm_email_messages whenever messages are added.
ALTER TABLE gtm_items ADD COLUMN needs_response BOOLEAN NOT NULL DEFAULT false;
-- When the newest reply (not an auto-reply) arrived; NULL for none.
ALTER TABLE gtm_items ADD COLUMN last_inbound_at TIMESTAMPTZ;
-- A person's "no response needed": when and who. It clears needs_response
-- until a reply newer than it arrives.
ALTER TABLE gtm_items ADD COLUMN response_dismissed_at TIMESTAMPTZ;
ALTER TABLE gtm_items ADD COLUMN response_dismissed_by TEXT NOT NULL DEFAULT '';
-- Enforce new writes immediately without scanning under ALTER TABLE's
-- exclusive lock. A separate migration validates existing rows.
ALTER TABLE gtm_items ADD CONSTRAINT gtm_items_response_dismissed_together
    CHECK ((response_dismissed_at IS NULL) = (response_dismissed_by = '')) NOT VALID;
-- The existing-table thread index is built concurrently in its own migration.

-- The stored copy of a GTM email thread's messages, ours (OUTBOUND) and the
-- replies (INBOUND). A message is stored once per org (its Gmail id), so
-- storing one again is a no-op: the send's own row (SEND), the sender's
-- refresh (FETCH) and a reply watcher (TRIGGER) can all meet it. An
-- OUTBOUND row the send wrote holds the subject and body as approved and
-- sent; every other row is what Gmail returned. body_text is at most 20000
-- characters and NULL once purged (body_purged_at) or when Gmail had none.
-- Everything a correspondent wrote or that names them is withheld from the
-- read-only role (forge:secret below).
CREATE TABLE gtm_email_messages (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    item_id TEXT NOT NULL CHECK (item_id <> ''),
    gmail_message_id TEXT NOT NULL CHECK (gmail_message_id <> ''),
    gmail_thread_id TEXT NOT NULL DEFAULT '',
    direction TEXT NOT NULL
        CHECK (direction IN ('GTM_EMAIL_DIRECTION_OUTBOUND', 'GTM_EMAIL_DIRECTION_INBOUND')),
    from_addr TEXT NOT NULL DEFAULT '',
    to_addrs TEXT[] NOT NULL DEFAULT '{}',
    cc_addrs TEXT[] NOT NULL DEFAULT '{}',
    subject TEXT NOT NULL DEFAULT '',
    snippet TEXT NOT NULL DEFAULT '',
    body_text TEXT CONSTRAINT gtm_email_messages_body_text_len CHECK (char_length(body_text) <= 20000),
    -- Whether body_text was cut (to 20000 characters, or by Gmail's read).
    body_truncated BOOLEAN NOT NULL DEFAULT false,
    -- An auto-reply or out-of-office answer: stored, but it never sets
    -- needs_response.
    auto_reply BOOLEAN NOT NULL DEFAULT false,
    -- Its Message-ID header ('' until Gmail's copy is read).
    rfc822_message_id TEXT NOT NULL DEFAULT '',
    sent_at TIMESTAMPTZ NOT NULL,
    ingested_via TEXT NOT NULL
        CHECK (ingested_via IN ('GTM_EMAIL_INGESTED_VIA_SEND', 'GTM_EMAIL_INGESTED_VIA_TRIGGER', 'GTM_EMAIL_INGESTED_VIA_FETCH')),
    body_purged_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_email_messages_item_same_org_fkey FOREIGN KEY (org_id, item_id)
        REFERENCES gtm_items (org_id, id) ON DELETE CASCADE,
    CONSTRAINT gtm_email_messages_org_id_gmail_message_id_key UNIQUE (org_id, gmail_message_id),
    CONSTRAINT gtm_email_messages_purged_has_no_body CHECK (body_purged_at IS NULL OR body_text IS NULL)
);
CREATE INDEX gtm_email_messages_org_id_item_id_sent_at_idx ON gtm_email_messages (org_id, item_id, sent_at);
-- Correspondents' addresses and words: kept from the read-only role (forge db query).
COMMENT ON COLUMN gtm_email_messages.from_addr IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.to_addrs IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.cc_addrs IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.subject IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.snippet IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.body_text IS 'forge:secret';
COMMENT ON COLUMN gtm_email_messages.rfc822_message_id IS 'forge:secret';
