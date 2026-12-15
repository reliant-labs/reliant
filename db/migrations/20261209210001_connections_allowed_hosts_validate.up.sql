-- forge:backward-compatible — validates the two CHECKs the previous migration added NOT VALID; no row is written and neither blocks reads or writes while it scans.
-- Migration: connections_allowed_hosts_validate
--
-- VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE, in its own transaction.
ALTER TABLE connections VALIDATE CONSTRAINT connections_allowed_hosts_len;
ALTER TABLE connections VALIDATE CONSTRAINT connections_access_mode_check;
