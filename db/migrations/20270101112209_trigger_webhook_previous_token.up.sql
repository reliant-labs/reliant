-- forge:backward-compatible — adds three nullable columns and a trigger that only ever writes those three; the previous release neither reads nor writes them, every write of its own goes through as before, and its webhook receiver goes on refusing a replaced token at once
--
-- Renewing the connection of a `source: alerting` webhook hands the control
-- plane a new token, which Alertmanager uses only once it has read it. Until
-- then it sends the old one. webhook_token_previous_hash is that old token's
-- hash, accepted until webhook_token_previous_until. There is at most one.
-- webhook_token_pending_keeps_previous says whether promoting the pending token
-- leaves the current one behind like this: not when a person rotated the token,
-- nor when the automation was off. Switching the automation off, or moving its
-- project to another organization, sets it to false also with no token pending:
-- the current one then ends with the next.
--
-- The trigger below ends the previous token on the writes that must end it,
-- whichever release makes them: during a rolling deploy the previous release
-- rotates, adopts, switches off and moves without knowing these columns. It
-- stays in place after a rollback, where it goes on clearing them.
ALTER TABLE triggers ADD COLUMN webhook_token_previous_hash bytea;
ALTER TABLE triggers ADD COLUMN webhook_token_previous_until timestamptz;
ALTER TABLE triggers ADD COLUMN webhook_token_pending_keeps_previous boolean;

COMMENT ON COLUMN triggers.webhook_token_previous_hash IS 'forge:secret';

CREATE FUNCTION end_previous_webhook_token() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    -- Off, another person's or another organization's.
    ended boolean := NOT NEW.enabled
        OR NEW.user_id IS DISTINCT FROM OLD.user_id
        OR NEW.org_id IS DISTINCT FROM OLD.org_id;
BEGIN
    -- The flag goes with the pending token it was stored with. One set with no
    -- token pending stays for the next.
    IF OLD.webhook_token_pending_hash IS NOT NULL AND NEW.webhook_token_pending_hash IS NULL THEN
        NEW.webhook_token_pending_keeps_previous := NULL;
    END IF;
    IF ended THEN
        NEW.webhook_token_pending_keeps_previous := FALSE;
    END IF;

    -- A new current token keeps only the one it replaces. A token staged without
    -- the flag may be a person's rotation, by the previous release.
    IF ended
        OR (NEW.webhook_token_hash IS DISTINCT FROM OLD.webhook_token_hash
            AND NEW.webhook_token_previous_hash IS DISTINCT FROM OLD.webhook_token_hash)
        OR (OLD.webhook_token_pending_hash IS NULL AND NEW.webhook_token_pending_hash IS NOT NULL
            AND NEW.webhook_token_pending_keeps_previous IS NOT TRUE) THEN
        NEW.webhook_token_previous_hash := NULL;
        NEW.webhook_token_previous_until := NULL;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER end_previous_webhook_token
BEFORE UPDATE OF enabled, user_id, org_id, webhook_token_hash, webhook_token_pending_hash ON triggers
FOR EACH ROW EXECUTE FUNCTION end_previous_webhook_token();
