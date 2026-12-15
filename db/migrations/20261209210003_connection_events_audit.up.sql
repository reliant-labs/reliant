-- forge:backward-compatible — adds nullable columns the previous release neither writes nor reads; existing rows keep NULL.
-- Migration: connection_events_audit
--
-- What a use of a connection records beyond who and when: the host and method
-- of a request (never its path or query), the response status, the outcome,
-- the grant that allowed it, the principal it was matched against and, for a
-- refusal, why.
ALTER TABLE connection_events
    ADD COLUMN host text,
    ADD COLUMN method text,
    ADD COLUMN http_status integer,
    ADD COLUMN outcome text,
    ADD COLUMN grant_id text,
    ADD COLUMN principal jsonb,
    ADD COLUMN reason text;
