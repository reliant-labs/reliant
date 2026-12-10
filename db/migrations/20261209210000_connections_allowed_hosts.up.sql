-- forge:backward-compatible — adds two columns the previous release never reads (a nullable host list and a mode that defaults to the owner-only rule every existing row already follows); both CHECKs are added NOT VALID, so the lock is a catalog change only.
-- Migration: connections_allowed_hosts
--
-- allowed_hosts pins a credential to the hosts it may be sent to; NULL is a
-- connection created before the column existed. access_mode says who may use
-- the connection: 'owner' is the rule every connection follows today, 'grants'
-- adds an explicit grant (connection_grants). Neither column is ever updated
-- after the row is created.
ALTER TABLE connections
    ADD COLUMN allowed_hosts text[],
    ADD COLUMN access_mode text NOT NULL DEFAULT 'owner';

ALTER TABLE connections
    ADD CONSTRAINT connections_allowed_hosts_len CHECK (allowed_hosts IS NULL OR cardinality(allowed_hosts) BETWEEN 1 AND 20) NOT VALID,
    ADD CONSTRAINT connections_access_mode_check CHECK (access_mode IN ('owner', 'grants')) NOT VALID;

-- Written once, at creation: the generated update never rewrites them.
COMMENT ON COLUMN connections.allowed_hosts IS 'forge:immutable';
COMMENT ON COLUMN connections.access_mode IS 'forge:immutable';
