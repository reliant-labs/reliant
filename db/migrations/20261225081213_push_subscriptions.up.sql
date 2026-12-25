-- forge:backward-compatible — a new table; the previous release never names it

-- Web Push subscriptions: one row per browser a person turned notifications on
-- in. The endpoint is a URL at the browser vendor's push service, supplied by
-- the browser; with p256dh and auth it is all a server needs to send that
-- browser a message, so all three are secrets and none is ever returned.
--
-- A browser has one subscription for our worker, so an endpoint is one row:
-- a second person turning notifications on in the same browser takes the row
-- over, and the first stops being notified there.
--
-- session_id_hash is the sign-in session the browser held (auth_sessions, the
-- managed identity's server-side sessions). The cascade is the sign-out rule:
-- whatever ends the session (signing out, signing the device out from
-- elsewhere, a password reset, expiry) ends its notifications with it. NULL
-- for a sign-in with no server-side session, where the browser drops its own
-- subscription as it signs out.
--
-- vapid_public_key is the server key the browser subscribed with: a push
-- service refuses a message signed with any other, so after a key rotation the
-- old rows are known to be dead.
CREATE TABLE push_subscriptions (
    id               text        NOT NULL PRIMARY KEY,
    user_id          text        NOT NULL,
    session_id_hash  bytea       REFERENCES auth_sessions(id_hash) ON DELETE CASCADE,
    endpoint         text        NOT NULL UNIQUE CHECK (length(endpoint) BETWEEN 1 AND 2048),
    p256dh           text        NOT NULL,
    auth             text        NOT NULL,
    vapid_public_key text        NOT NULL,
    label            text        NOT NULL CHECK (length(label) BETWEEN 1 AND 100),
    created_at       timestamptz NOT NULL DEFAULT now(),
    last_sent_at     timestamptz,
    last_test_at     timestamptz
);
CREATE INDEX push_subscriptions_user_idx ON push_subscriptions (user_id, created_at);
CREATE INDEX push_subscriptions_session_idx ON push_subscriptions (session_id_hash) WHERE session_id_hash IS NOT NULL;
COMMENT ON COLUMN push_subscriptions.session_id_hash IS 'forge:secret';
COMMENT ON COLUMN push_subscriptions.endpoint IS 'forge:secret';
COMMENT ON COLUMN push_subscriptions.p256dh IS 'forge:secret';
COMMENT ON COLUMN push_subscriptions.auth IS 'forge:secret';
