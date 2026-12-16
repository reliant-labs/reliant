-- Migration: waits
-- Created: 2026-12-16T05:26:14Z
--
-- The schema is the 378 migration(s) in this directory, applied in order (newest: 20261215215851_webhook_redelivery_dispatch.up.sql). To read it:
--   forge project shapes --kind table          every table, with the file:line declaring it
--   forge db introspect --dsn "$DATABASE_URL"  the schema a database actually has
--   forge db migration new <name> --context    a new file with the schema written into it
--
-- forge:backward-compatible — two new tables; the previous release never reads or writes them.
--
-- waits: an agent parked its chat on a condition (wait_for). The row is the
-- wait's whole lifecycle and its history: open → resolved → delivered, or
-- cancelled. Every transition is a compare-and-set on state.
CREATE TABLE waits (
    -- "w_" + uuid.
    id text PRIMARY KEY,
    org_id text NOT NULL,
    -- The chat's owner at registration: the identity every condition read runs as.
    user_id text NOT NULL,
    chat_id text NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    -- The chat's main thread (only the main agent can wait).
    thread_id text NOT NULL,
    -- The wait_for tool call that registered it; (chat_id, tool_call_id) makes a retried call return the same wait.
    tool_call_id text NOT NULL,
    title text NOT NULL,
    mode text NOT NULL CHECK (mode IN ('any', 'all')),
    -- protojson of the normalized []reliant.v1.WaitCondition.
    conditions jsonb NOT NULL,
    -- Per condition: met, evidence, last error, ETag (all-mode progress).
    leaf_state jsonb NOT NULL DEFAULT '[]',
    resume_note text NOT NULL DEFAULT '',
    deadline timestamptz NOT NULL,
    state text NOT NULL CHECK (state IN ('open', 'resolved', 'delivered', 'cancelled')),
    outcome text CHECK (outcome IN ('met', 'timed_out', 'cancelled', 'failed')),
    -- Which conditions were met and their evidence; a cancel's reason and who cancelled.
    outcome_detail jsonb,
    -- When the scanner next acts on the wait: evaluates an open one, or
    -- retries delivering a resolved one whose delivery failed (NULL: at once).
    -- Always NULL once delivered or cancelled.
    next_check_at timestamptz,
    check_count integer NOT NULL DEFAULT 0,
    last_checked_at timestamptz,
    last_error text,
    -- Why checking is impaired, e.g. 'github_reconnect_needed' (shown in the UI).
    degraded text,
    -- Carried to the resumed run. Written by the server from the registering
    -- run's context, never from model or client input.
    acting_identity text NOT NULL DEFAULT '',
    automation text NOT NULL DEFAULT '',
    unattended boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    delivered_at timestamptz,
    delivered_message_id text,
    deliver_attempts integer NOT NULL DEFAULT 0,
    CONSTRAINT waits_chat_tool_call_key UNIQUE (chat_id, tool_call_id),
    -- An open wait has no outcome; every other state has one.
    CONSTRAINT waits_outcome_matches_state CHECK ((state = 'open') = (outcome IS NULL)),
    -- Only an open or a resolved (still undelivered) wait is scheduled.
    CONSTRAINT waits_next_check_only_pending CHECK (state IN ('open', 'resolved') OR next_check_at IS NULL),
    CONSTRAINT waits_delivered_has_time CHECK (state <> 'delivered' OR delivered_at IS NOT NULL)
);

-- The scanner's due claim.
CREATE INDEX waits_due_idx ON waits (next_check_at) WHERE state = 'open';
-- Resolved waits whose result is not delivered yet.
CREATE INDEX waits_undelivered_idx ON waits (resolved_at) WHERE state = 'resolved';
-- Per-chat cap and the chat's waiting band.
CREATE INDEX waits_chat_open_idx ON waits (chat_id) WHERE state = 'open';
-- Per-org cap.
CREATE INDEX waits_org_open_idx ON waits (org_id) WHERE state = 'open';
-- A person's own waits (ListWaits without a chat).
CREATE INDEX waits_user_created_idx ON waits (user_id, created_at DESC);

-- wait_watches: the event routing keys of a wait, one row per (repository,
-- event family) an event-backed condition watches. An event only makes the
-- matching open waits due now; it never decides one.
CREATE TABLE wait_watches (
    wait_id text NOT NULL REFERENCES waits(id) ON DELETE CASCADE,
    -- 'github'.
    provider text NOT NULL,
    -- The provider's repository id (rename-safe; webhook.Event.ResourceKey).
    resource text NOT NULL,
    -- 'pull_request' | 'pull_request_review' | 'push' | 'check_suite'.
    family text NOT NULL,
    PRIMARY KEY (wait_id, provider, resource, family)
);

CREATE INDEX wait_watches_route_idx ON wait_watches (provider, resource, family);
