-- forge:backward-compatible — one nullable column; the previous release neither reads nor writes it, and its inserts leave it NULL.

-- Migration: connection_minted_token
-- Created: 2026-12-15T11:43:17Z
--
-- The access token Reliant minted to be a connection's credential
-- (ConnectionService.CreateReliantTokenConnection: Reliant Cloud's
-- vuln:read token, minted for the signed-in person instead of pasted). It is
-- the token's id at the token authority (control-plane's access_tokens, or
-- reliant's own on a self-hosted deployment), never a secret: deleting the
-- connection revokes that token by id. NULL for every other connection,
-- including an api_key connection whose token the user pasted, which Reliant
-- did not mint and does not revoke.
ALTER TABLE connections ADD COLUMN minted_token_id text;

COMMENT ON COLUMN connections.minted_token_id IS 'The access token id Reliant minted as this connection''s credential (CreateReliantTokenConnection); revoked when the connection is deleted. NULL when the user supplied the credential.';
