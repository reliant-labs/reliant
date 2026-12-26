-- forge:backward-compatible — one new table; the previous release never names it.

-- Migration: machine_drives
-- Created: 2026-12-26T05:55:00Z
--
-- What each machine's daemon last read of its drives' wear and health, and
-- whether the machine's owner lets it use sudo to read them.
--
--   report        a reliant.v1.DriveReport as protojson; '' when it sent none
--   sudo_allowed  off until the owner switches it on. It holds for user_id
--                 only: a machine that comes back under another owner starts
--                 with it off.
--
-- daemon_id has no foreign key, as in machine_samples. The account purge
-- deletes a person's rows by user_id.
--
-- Rollback: none needed. The previous release never names this table.

CREATE TABLE machine_drives (
    daemon_id text PRIMARY KEY CHECK (daemon_id <> ''),
    user_id text NOT NULL CHECK (user_id <> ''),
    report text NOT NULL DEFAULT '',
    sudo_allowed boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX machine_drives_user_idx ON machine_drives (user_id);
