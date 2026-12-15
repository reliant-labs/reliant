-- forge:backward-compatible — adds a nullable column and an index on it that the previous release neither reads nor writes.

-- The machine fingerprint a self-hosted daemon reported when it last
-- registered (DaemonRegister.machine_fingerprint): a salted one-way hash of the
-- OS machine id and the OS user the daemon runs as, never the raw id. A daemon
-- that registers with no saved daemon id (started from another directory, or
-- its saved id lost) is matched back to its owner's one offline machine with
-- the same fingerprint before the hostname fallback, which a macOS hostname
-- flip (*.lan / *.local) defeats. NULL for managed machines, daemons running
-- in a container, and daemons that predate the field.
ALTER TABLE daemons ADD COLUMN machine_fingerprint TEXT;

-- The lookup is always scoped to one owner. daemons holds one row per
-- machine, so building the index inside this migration's transaction is
-- brief.
CREATE INDEX idx_daemons_user_machine_fingerprint
    ON daemons (user_id, machine_fingerprint)
    WHERE machine_fingerprint IS NOT NULL;
