-- forge:backward-compatible — new tables only; the previous release never names them.

-- Migration: notification_delivery
-- Created: 2026-12-24T20:41:34Z
--
-- Telling a person outside the app what waits in their Inbox (internal/notify):
-- a direct message in Slack, later a push message. The Inbox stays the only
-- source of what needs them; these tables hold who wants to be told, how, and
-- what they were already told. No row holds a message's text.
--
-- notification_channels: one person's settings for one channel. No row, or
-- enabled false, sends nothing.
--   connection_id, connection_org_id   the saved connection to send with, and
--             the org that owns it ('' for the person's own). An org's
--             connection carries only that org's items.
--   address   where the channel reaches the person (a Slack member id)
--   blocked, needs_you, automations, notices   when each group is sent
--   quiet_*, digest_minute   minutes after midnight in time_zone
--   include_titles   name the chat, whose title can be the person's own words
--   enabled_at    when it was last turned on: what was open before is not sent
--   baseline_at   when those open items were recorded; NULL until then
--   problem       why the last send failed, '' once one works
--   check_at      when the person's Inbox is next looked at for this channel. A
--             server moves it on as it takes the row, so servers share the work
--             and a crashed one delays a person by one interval
--   updated_at    when the person last changed the settings: a message is only
--             claimed while it is unchanged, so turning a channel off is final
--
-- notification_messages: one row per message handed to a channel, written
-- before it is sent. One daily summary per person, channel, org and local day.
--
-- notification_items: one row per person, channel and Inbox item, so an item is
-- claimed by one message only, whichever server sends it.
--   state     waiting; sending (claimed by message_id); sent; uncertain (it may
--             have been sent); skipped (never to be sent)
--   mentions  how many messages that named it were, or may have been, sent
--
-- user_id is users.id and org_id control-plane's organizations.id; neither has
-- a foreign key, as in inbox_notices. The account purge deletes a person's rows.
--
-- Retention: the sender deletes items not open for 90 days, and messages older
-- than that.
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE notification_channels (
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    channel TEXT NOT NULL CHECK (channel <> ''),
    enabled BOOLEAN NOT NULL DEFAULT false,
    connection_id TEXT NOT NULL DEFAULT '',
    connection_org_id TEXT NOT NULL DEFAULT '',
    address TEXT NOT NULL DEFAULT '',
    blocked TEXT NOT NULL CHECK (blocked IN ('off', 'now', 'digest')),
    needs_you TEXT NOT NULL CHECK (needs_you IN ('off', 'now', 'digest')),
    automations TEXT NOT NULL CHECK (automations IN ('off', 'now', 'digest')),
    notices TEXT NOT NULL CHECK (notices IN ('off', 'now', 'digest')),
    time_zone TEXT NOT NULL CHECK (time_zone <> ''),
    quiet_enabled BOOLEAN NOT NULL,
    quiet_start INTEGER NOT NULL CHECK (quiet_start BETWEEN 0 AND 1439),
    quiet_end INTEGER NOT NULL CHECK (quiet_end BETWEEN 0 AND 1439),
    quiet_allow_blocked BOOLEAN NOT NULL,
    digest_minute INTEGER NOT NULL CHECK (digest_minute BETWEEN 0 AND 1439),
    include_titles BOOLEAN NOT NULL,
    enabled_at TIMESTAMPTZ,
    baseline_at TIMESTAMPTZ,
    problem TEXT NOT NULL DEFAULT '',
    problem_at TIMESTAMPTZ,
    check_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, channel),
    CHECK (NOT enabled OR enabled_at IS NOT NULL)
);

-- Each pass takes the channels that are on and due.
CREATE INDEX notification_channels_due_idx ON notification_channels (check_at) WHERE enabled;

CREATE TABLE notification_messages (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    channel TEXT NOT NULL CHECK (channel <> ''),
    -- '' in a deployment without orgs.
    org_id TEXT NOT NULL,
    reason TEXT NOT NULL CHECK (reason IN ('now', 'reminder', 'digest')),
    state TEXT NOT NULL CHECK (state IN ('sending', 'sent', 'uncertain', 'not_sent')),
    item_count INTEGER NOT NULL CHECK (item_count > 0),
    -- The local day a daily summary is for.
    digest_day DATE,
    problem TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    CHECK ((reason = 'digest') = (digest_day IS NOT NULL))
);

CREATE INDEX notification_messages_user_idx ON notification_messages (user_id, channel, created_at DESC);
CREATE INDEX notification_messages_created_idx ON notification_messages (created_at);

-- One daily summary a day, unless the one tried was certainly not sent.
CREATE UNIQUE INDEX notification_messages_digest_key ON notification_messages (user_id, channel, org_id, digest_day)
    WHERE digest_day IS NOT NULL AND state <> 'not_sent';

CREATE TABLE notification_items (
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    channel TEXT NOT NULL CHECK (channel <> ''),
    -- InboxItem.item_id.
    item_id TEXT NOT NULL CHECK (item_id <> ''),
    state TEXT NOT NULL CHECK (state IN ('waiting', 'sending', 'sent', 'uncertain', 'skipped')),
    mentions INTEGER NOT NULL DEFAULT 0 CHECK (mentions >= 0),
    message_id TEXT NOT NULL DEFAULT '',
    -- When a pass first and (to the day) last found it open.
    first_seen_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    state_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, channel, item_id)
);

CREATE INDEX notification_items_last_seen_idx ON notification_items (last_seen_at);

-- What a message claimed: read when it is settled, or found abandoned.
CREATE INDEX notification_items_sending_idx ON notification_items (message_id) WHERE state = 'sending';
