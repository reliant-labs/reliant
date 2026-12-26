-- forge:backward-compatible — new tables only; the previous release never names them.

-- Migration: machine_monitoring
-- Created: 2026-12-26T04:22:49Z, re-versioned 2026-12-26T08:12:18Z
--
-- What each connected machine's daemon reported of the machine over time, and
-- the alerts judged from it (internal/machinemonitor).
--
-- machine_samples: one row per connected machine per minute, written by the
-- gateway that holds its stream. sampled_at is the gateway's clock. A reading
-- the daemon did not send is NULL, never 0: an older daemon sends no
-- pressure, and macOS and Windows have none. Ratios are from 0 to 1.
--   cpu_busy, disk_busy, disk_request_ms   the mean of the minute's heartbeats
--   *_some, *_full        the kernel's 60-second pressure average
--   disk_*                the fullest volume: the least free share
-- Retention: 7 days (internal/machinemonitor deletes older rows hourly).
--
-- machine_alerts: one row per time something was wrong with a machine.
--   kind       core.MachineAlertKind: disk_full, disk_saturated, disconnected
--   ended_at   NULL while it lasts; at most one such row per machine, kind and
--              volume
--   value      the newest reading it was judged on, peak the worst
--   volume     the volume a disk_full alert is about
-- Retention: 30 days after it ended.
--
-- daemon_id has no foreign key: the registry deletes and re-creates a
-- machine's daemons row, and its history must outlive that. The account purge
-- deletes a person's rows by user_id.
--
-- Rollback: none needed. The previous release never names these tables.

CREATE TABLE machine_samples (
    daemon_id text NOT NULL CHECK (daemon_id <> ''),
    sampled_at timestamptz NOT NULL,
    user_id text NOT NULL CHECK (user_id <> ''),
    cpus double precision,
    load1 double precision,
    cpu_busy double precision,
    cpu_some double precision,
    mem_total_bytes bigint,
    mem_available_bytes bigint,
    mem_some double precision,
    io_some double precision,
    io_full double precision,
    disk_busy double precision,
    disk_request_ms double precision,
    disk_total_bytes bigint,
    disk_free_bytes bigint,
    disk_volume text NOT NULL DEFAULT '',
    PRIMARY KEY (daemon_id, sampled_at)
);

-- The judging pass reads the last minutes of every machine; the retention
-- pass deletes the oldest.
CREATE INDEX machine_samples_sampled_at_idx ON machine_samples (sampled_at);
CREATE INDEX machine_samples_user_idx ON machine_samples (user_id);

CREATE TABLE machine_alerts (
    id text PRIMARY KEY CHECK (id <> ''),
    user_id text NOT NULL CHECK (user_id <> ''),
    daemon_id text NOT NULL CHECK (daemon_id <> ''),
    kind text NOT NULL CHECK (kind <> ''),
    volume text NOT NULL DEFAULT '',
    value double precision NOT NULL DEFAULT 0,
    peak double precision NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    ended_at timestamptz
);

CREATE UNIQUE INDEX machine_alerts_open_idx ON machine_alerts (daemon_id, kind, volume) WHERE ended_at IS NULL;
CREATE INDEX machine_alerts_user_idx ON machine_alerts (user_id, started_at);
CREATE INDEX machine_alerts_ended_idx ON machine_alerts (ended_at) WHERE ended_at IS NOT NULL;
