-- forge:backward-compatible — a new table and a new nullable column the previous release never reads or writes.

-- Migration: oauth_client_registrations
-- Created: 2026-12-02T09:55:53Z
--
-- The OAuth clients Reliant registered itself at an MCP server's
-- authorization server (dev-docs/design/integration-mcp-backend.md §7.4):
-- one row per dynamic client registration (dcr) or client ID metadata
-- document (cimd) client. The api server registers them at runtime, so they
-- cannot be deployment secrets.
--
-- A registration is keyed by (integration, issuer, redirect URI): the
-- redirect URI holds PUBLIC_URL and the integration id, so a changed public
-- URL gets a fresh client and two integrations never share one. At most one
-- registration per key is active (invalidated_at IS NULL); invalidating one
-- (invalid_client, an expired secret) lets the next Start register again.
-- A registration is never deleted while a connection references it: refresh
-- tokens are bound to the client that obtained them, and a connection finds
-- its registration by (integration_id, client_id).
--
-- The endpoints are stored on the row, so refresh and revoke never depend on
-- discovery. Secrets are vault-sealed, with AAD = id + the column's purpose
-- ('client_secret', 'registration_access_token').
--
-- oauth_flows.client_registration_id records which registration an mcp_oauth
-- flow started with, so Complete exchanges the code with that client. NULL
-- for every other flow, as for every flow before it.
--
-- Rollback: none needed. The previous release never names the table or the
-- column; an mcp_oauth flow in flight at a rollback cannot be completed by
-- it (it has no mcp_oauth provider) and expires.
CREATE TABLE oauth_client_registrations (
    id                               text PRIMARY KEY,
    integration_id                   text NOT NULL,
    issuer                           text NOT NULL,
    redirect_uri                     text NOT NULL,
    method                           text NOT NULL CHECK (method IN ('dcr', 'cimd')),
    client_id                        text NOT NULL,
    client_secret_sealed             bytea,
    token_endpoint_auth_method       text NOT NULL,
    registration_access_token_sealed bytea,
    registration_client_uri          text,
    authorization_endpoint           text NOT NULL,
    token_endpoint                   text NOT NULL,
    revocation_endpoint              text,
    client_secret_expires_at         timestamptz,
    created_at                       timestamptz NOT NULL DEFAULT now(),
    invalidated_at                   timestamptz
);
CREATE UNIQUE INDEX oauth_client_registrations_active
    ON oauth_client_registrations (integration_id, issuer, redirect_uri) WHERE invalidated_at IS NULL;
CREATE UNIQUE INDEX oauth_client_registrations_client
    ON oauth_client_registrations (integration_id, client_id);
COMMENT ON COLUMN oauth_client_registrations.client_secret_sealed IS 'forge:secret';
COMMENT ON COLUMN oauth_client_registrations.registration_access_token_sealed IS 'forge:secret';
COMMENT ON COLUMN oauth_client_registrations.token_endpoint IS 'forge:readable the authorization server''s public token endpoint URL, not a credential';
COMMENT ON COLUMN oauth_client_registrations.token_endpoint_auth_method IS 'forge:readable the registered client authentication method name (none, client_secret_post), not a credential';

-- Adding a nullable column with no default is a catalog-only change; the
-- lock_timeout keeps it from queueing behind a long transaction.
SET LOCAL lock_timeout = '5s';
ALTER TABLE oauth_flows ADD COLUMN client_registration_id text;
COMMENT ON COLUMN oauth_flows.client_registration_id IS 'The oauth_client_registrations row an mcp_oauth flow started with; NULL for every other flow';
