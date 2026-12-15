-- forge:backward-compatible — adds one nullable column; the previous release neither reads nor writes it, and its webhook receiver keeps opening triggers by webhook_token_hash alone
--
-- A `source: alerting` webhook's token is handed to the control plane before
-- its hash is stored here. webhook_token_pending_hash is the hash of the token
-- being handed over, written BEFORE the control plane is: the receiver accepts
-- it beside webhook_token_hash, so a token the control plane took is never
-- refused while the write that promotes it to webhook_token_hash has failed,
-- and the alert-receiver sweep re-provisions every trigger left with one.
ALTER TABLE triggers ADD COLUMN webhook_token_pending_hash bytea;

COMMENT ON COLUMN triggers.webhook_token_pending_hash IS 'forge:secret';
