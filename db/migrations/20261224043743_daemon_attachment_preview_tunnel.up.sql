-- forge:backward-compatible — adds one column, NOT NULL with a constant default, so adding it rewrites nothing; the previous release neither reads nor writes it, and its inserts take the default, which reads as "no preview tunnel".

-- Migration: daemon_attachment_preview_tunnel
--
-- Whether a self-hosted machine's preview tunnel is open, as its heartbeat
-- last reported it (DaemonHeartbeat.preview_tunnel_open). The app offers a
-- preview link only for a machine that has one: without it, a link to a
-- machine whose owner turned previews off, or whose daemon is too old, leads
-- nowhere.
--
-- It lives on the attachment lease beside detected_ports, because it
-- describes the live session: the next session starts without one
-- (UpsertDaemonAttachment).

ALTER TABLE daemon_attachment
    ADD COLUMN preview_tunnel_open boolean DEFAULT false NOT NULL;
