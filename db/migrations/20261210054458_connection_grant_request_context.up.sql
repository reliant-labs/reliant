-- forge:backward-compatible — adds four nullable columns and one boolean column with a default (false) to connection_grant_requests; the previous release neither writes nor reads them, so every row it inserts still satisfies every constraint, and the pending-request unique index is unchanged.

-- Migration: connection_grant_request_context
--
-- What a request's digest was computed in: whose account workflows, which
-- project catalog, which machine, with which precedence. An approval
-- recomputes the digest in this same context, so a request filed by a run is
-- not judged stale (or approved) against another context's definitions. None
-- of it is part of the request's identity: asking again for the same version
-- from another context is still the one pending request.

ALTER TABLE connection_grant_requests
    ADD COLUMN context_user_id text,
    ADD COLUMN context_project_id text,
    ADD COLUMN context_daemon_id text,
    ADD COLUMN context_project_first boolean NOT NULL DEFAULT false,
    ADD COLUMN context_draft_root text;
