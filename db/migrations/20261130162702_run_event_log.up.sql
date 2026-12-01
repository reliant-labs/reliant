-- forge:backward-compatible — two new tables that the previous release never names; its writers keep writing chat_updates exactly as before (they just project nothing), and nothing it reads changes.

-- Migration: run_event_log
-- Created: 2026-11-30T16:27:02Z
--
-- The per-run event log of Reliant Engine (dev-docs/design/reliant-engine.md
-- §3.4, dev-docs/design/run-event-log.md): one append-only log per ROOT run
-- with a dense, monotonic seq, so a reader resumes with `seq > after_seq`.
-- It is a projection of what the run already writes, not a second source of
-- truth: every chat_updates insert (store.AppendChatUpdate,
-- store.SaveMessageAtomic) appends the matching run event in the same
-- transaction (store.ProjectRunEvent).
--
-- run_event_log_counters holds each run's last seq. The writer takes it with
-- an upsert, so its row lock is held to COMMIT: seq order is commit order and
-- a rollback takes the number back. lifecycle is the run's last run.* event,
-- which is how a repeated "started" (an activity retry) is dropped and a
-- "started" after a pause becomes run.resumed.
--
-- Keyed by chat with no foreign key, like chat_updates: the account purge
-- and the project delete remove them by chat_id beside it, hence the chat_id
-- indexes. Both tables are new and empty, so the indexes need no
-- CONCURRENTLY.

CREATE TABLE run_event_log (
    run_id text NOT NULL,
    seq bigint NOT NULL,
    chat_id text NOT NULL,
    workflow_id text NOT NULL,
    event_type text NOT NULL,
    event_version smallint NOT NULL DEFAULT 1,
    source_kind text NOT NULL,
    source_id text NOT NULL,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamp with time zone NOT NULL,
    CONSTRAINT run_event_log_pkey PRIMARY KEY (run_id, seq),
    CONSTRAINT run_event_log_seq_check CHECK (seq >= 1),
    -- The closed v1 type set (core.RunLogEventTypes; a test pins the two).
    CONSTRAINT run_event_log_event_type_check CHECK (event_type IN (
        'run.started', 'run.paused', 'run.resumed', 'run.completed', 'run.failed', 'run.canceled',
        'node.started', 'node.completed', 'node.failed',
        'approval.requested', 'approval.decided',
        'question.asked', 'question.answered',
        'message.delta', 'message.completed',
        'tool.called',
        'budget.exceeded')),
    CONSTRAINT run_event_log_source_kind_check CHECK (source_kind IN ('chat_update'))
);
COMMENT ON TABLE run_event_log IS
    'Per-run event log (Reliant Engine): a projection of the chat update ledger, appended in the ledger write''s transaction; seq is dense and monotonic per root run.';

CREATE INDEX idx_run_event_log_chat_id ON run_event_log (chat_id);

CREATE TABLE run_event_log_counters (
    run_id text NOT NULL,
    chat_id text NOT NULL,
    last_seq bigint NOT NULL,
    lifecycle text,
    CONSTRAINT run_event_log_counters_pkey PRIMARY KEY (run_id),
    CONSTRAINT run_event_log_counters_last_seq_check CHECK (last_seq >= 1),
    CONSTRAINT run_event_log_counters_lifecycle_check CHECK (lifecycle IN (
        'run.started', 'run.paused', 'run.resumed', 'run.completed', 'run.failed', 'run.canceled'))
);
COMMENT ON TABLE run_event_log_counters IS
    'Each run''s last run_event_log seq and lifecycle event; the row lock serializes a run''s appends.';

CREATE INDEX idx_run_event_log_counters_chat_id ON run_event_log_counters (chat_id);
