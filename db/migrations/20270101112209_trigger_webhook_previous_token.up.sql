-- forge:backward-compatible — adds three nullable columns; the previous release neither reads nor writes them, and its webhook receiver goes on refusing a replaced token at once
--
-- Renewing the connection of a `source: alerting` webhook hands the control
-- plane a new token, which Alertmanager uses only once it has read it. Until
-- then it sends the old one. webhook_token_previous_hash is that old token's
-- hash, accepted until webhook_token_previous_until. There is at most one.
-- webhook_token_pending_keeps_previous says whether promoting the pending token
-- leaves the current one behind like this: not when a person rotated the token,
-- nor when the automation was off. A project move to another organization sets it
-- to false also with no token pending: the current one then ends with the next.
ALTER TABLE triggers ADD COLUMN webhook_token_previous_hash bytea;
ALTER TABLE triggers ADD COLUMN webhook_token_previous_until timestamptz;
ALTER TABLE triggers ADD COLUMN webhook_token_pending_keeps_previous boolean;

COMMENT ON COLUMN triggers.webhook_token_previous_hash IS 'forge:secret';
