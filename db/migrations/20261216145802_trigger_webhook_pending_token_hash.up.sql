-- forge:backward-compatible — adds two nullable columns; the previous release neither reads nor writes them, and its webhook receiver keeps opening triggers by webhook_token_hash alone
--
-- A `source: alerting` webhook's token is handed to the control plane before
-- its hash is stored here. webhook_token_pending_hash is the hash of the token
-- being handed over, written BEFORE the control plane is: the receiver accepts
-- it beside webhook_token_hash, so a token the control plane took is never
-- refused while the write that promotes it to webhook_token_hash has failed.
-- webhook_token_pending_sealed is that token, sealed under the owner's vault
-- tenant, so a retry hands the control plane the SAME token instead of a third
-- one: whichever of the two the control plane holds stays accepted. Both are
-- cleared when the token is promoted.
ALTER TABLE triggers ADD COLUMN webhook_token_pending_hash bytea;
ALTER TABLE triggers ADD COLUMN webhook_token_pending_sealed bytea;

COMMENT ON COLUMN triggers.webhook_token_pending_hash IS 'forge:secret';
COMMENT ON COLUMN triggers.webhook_token_pending_sealed IS 'forge:secret';
