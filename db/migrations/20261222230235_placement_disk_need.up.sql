-- forge:backward-compatible — new nullable or defaulted columns; the previous release never names them, and a row it writes without them reads as a run that needs no disk, which is how it placed every run.

-- Migration: placement_disk_need
-- Created: 2026-12-22T23:02:35Z
--
-- A workflow's placement.min_free_disk and placement.disk_per_run
-- (internal/machinepool, dev-docs/design/machine-pools.md "Disk"): a pool
-- member takes a run only while the free disk it last reported, less what the
-- runs already placed on it may still write, is at least the run's
-- min_free_disk. All sizes are bytes.

-- What a firing's workflow asked for, resolved over its event. The chat it
-- launched holds placement_disk_per_run on its member while its run is live.
-- NULL: the workflow asks for none.
ALTER TABLE trigger_events
    ADD COLUMN placement_min_free_disk bigint,
    ADD COLUMN placement_disk_per_run bigint;

-- What a waiting run needs, so a run waiting for disk holds back no run that
-- could use the free slots now. 0: none.
ALTER TABLE machine_pool_waiters
    ADD COLUMN min_free_disk bigint NOT NULL DEFAULT 0,
    ADD COLUMN disk_per_run bigint NOT NULL DEFAULT 0;

-- What a workflow's own placement (daemon: {pool: …}) holds on its member
-- while its run is live. 0: none.
ALTER TABLE run_machine_placements
    ADD COLUMN disk_per_run bigint NOT NULL DEFAULT 0;
