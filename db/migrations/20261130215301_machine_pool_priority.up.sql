-- forge:backward-compatible — new defaulted/nullable columns, a CHECK every existing row passes (reserved_slots defaults to 0), and a new table; the previous release never reads or writes any of them, and places without the queue as it does today.

-- Migration: machine_pool_priority
-- Created: 2026-11-30T21:53:01Z
--
-- Priority placement for machine pools (reliant#4091,
-- dev-docs/design/machine-pools.md). A pool with max_runs_per_member > 0 is a
-- shared resource that runs of many workflows queue for; this orders the
-- queue across workflows by a placement priority (higher first, then FIFO)
-- and lets a pool hold slots back for high-priority runs.

-- Reserved slots. On every member, a run whose placement priority is below
-- reserved_min_priority may use at most max_runs_per_member - reserved_slots
-- slots; a run at or above it may use all of them. 0 reserves nothing (the
-- placement rule before this migration). Reserving needs a run limit, and
-- must leave at least one slot for everyone else.
ALTER TABLE machine_pools
    ADD COLUMN reserved_slots integer NOT NULL DEFAULT 0,
    ADD COLUMN reserved_min_priority integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT machine_pools_reserved_slots_valid CHECK (
        reserved_slots >= 0
        AND (reserved_slots = 0 OR (max_runs_per_member > 0 AND reserved_slots < max_runs_per_member AND reserved_min_priority >= 1))
    );

-- An activation's placement priority, over its workflow's placement.priority.
-- NULL: the workflow's placement.priority (0 when it declares none).
ALTER TABLE triggers ADD COLUMN placement_priority integer;

-- The placement priority a firing was resolved to, once: a FireTrigger
-- request's own placement_priority at creation, else the activation's, else
-- the workflow's placement.priority evaluated over the event. NULL until the
-- firing first needs it (and for every event of the previous release).
ALTER TABLE trigger_events ADD COLUMN placement_priority integer;

-- The runs waiting for a slot on a pool, one row per waiter:
--
--   machine_pool_id, waiter_key  the waiter's identity in its pool:
--                    'event:<trigger_event_id>' for a trigger firing (path A,
--                    internal/triggers) or 'run:<workflow_id>/<scope>' for a
--                    workflow's daemon: {pool: …} (path B, PlaceRunOnMachinePool)
--   trigger_event_id the firing waiting (path A); its row's delete drops it
--   workflow_id, scope
--                    the run waiting (path B): the run's workflows row (not a
--                    foreign key, as in run_machine_placements) and the
--                    placement's scope
--   priority         the waiter's placement priority, resolved once
--   seq              FIFO order among equal priorities, fixed at first enrollment
--   enqueued_at      when it first enrolled (aging counts from here)
--   last_seen_at     when it last asked; a waiter that stops asking expires
--
-- Rollback: none needed. The previous release never names the table.
CREATE SEQUENCE machine_pool_waiters_seq AS bigint;

CREATE TABLE machine_pool_waiters (
    machine_pool_id  text NOT NULL REFERENCES machine_pools (id) ON DELETE CASCADE,
    waiter_key       text NOT NULL,
    user_id          text NOT NULL,
    project_id       text NOT NULL,
    trigger_event_id text REFERENCES trigger_events (id) ON DELETE CASCADE,
    workflow_id      text,
    scope            text NOT NULL DEFAULT '',
    priority         integer NOT NULL DEFAULT 0,
    seq              bigint NOT NULL DEFAULT nextval('machine_pool_waiters_seq'),
    enqueued_at      timestamptz NOT NULL DEFAULT now(),
    last_seen_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (machine_pool_id, waiter_key),
    CONSTRAINT machine_pool_waiters_one_kind CHECK ((trigger_event_id IS NULL) <> (workflow_id IS NULL))
);
ALTER SEQUENCE machine_pool_waiters_seq OWNED BY machine_pool_waiters.seq;

-- A pool's queue, in order.
CREATE INDEX machine_pool_waiters_queue ON machine_pool_waiters (machine_pool_id, priority DESC, seq);
-- The trigger_events FK's cascade, and dequeuing a firing.
CREATE INDEX machine_pool_waiters_event ON machine_pool_waiters (trigger_event_id) WHERE trigger_event_id IS NOT NULL;
-- Dequeuing a run.
CREATE INDEX machine_pool_waiters_run ON machine_pool_waiters (workflow_id, scope) WHERE workflow_id IS NOT NULL;
