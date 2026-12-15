-- forge:backward-compatible — adds three columns, each NOT NULL with a constant default or nullable, so adding them rewrites nothing; the previous release neither reads nor writes them, and its inserts take the defaults, which read as "no restart in progress".

-- Migration: daemon_attachment_upgrade
--
-- The restart a machine's daemon is going through, as its heartbeat last
-- reported it (reliantv1.DaemonUpgradeStatus). While it drains for a restart
-- the gateway sends it no new tool call, and each one waits for it to come
-- back. The gateway knew; nothing stored it, so the registry called the
-- machine connected and every chat waiting on it read "waiting for your
-- machine" with no reason and no end: on 2026-12-10 an owner's 7-minute drain
-- of ovh-build-1 looked like 14 chats losing their machine at once.
--
-- It lives on the attachment lease beside the machine's health, because it
-- describes the live session: the restart ends the stream, and the next
-- session's attachment starts with none (UpsertDaemonAttachment).
--
--   upgrade_state     '' (none reported, or current), 'updating', 'drained',
--                     'awaiting_owner', 'failed' or 'staged'
--   upgrade_deadline  when a drain ends at the latest; NULL when none
--   upgrade_detail    the daemon's explanation, for a person or an agent

ALTER TABLE daemon_attachment
    ADD COLUMN upgrade_state text DEFAULT '' NOT NULL,
    ADD COLUMN upgrade_deadline timestamp with time zone,
    ADD COLUMN upgrade_detail text DEFAULT '' NOT NULL;
