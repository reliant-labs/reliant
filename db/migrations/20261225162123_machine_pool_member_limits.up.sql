-- forge:backward-compatible — one defaulted column the previous release neither reads nor writes (its upsert names its columns, so it keeps what is stored); it places on every member by the pool's own limits, as it does today.

-- Migration: machine_pool_member_limits
-- Created: 2026-12-25T04:57:31Z
--
-- A pool's max_runs_per_member and reserved_slots hold for every member alike.
-- member_limits holds the exceptions, by machine id, so a smaller machine can
-- share a pool with a larger one:
--
--   {"<daemon id>": {"max_runs": 2, "reserved_slots": 0}}
--
-- max_runs replaces max_runs_per_member on that machine, and reserved_slots
-- (optional: absent is the pool's own) replaces reserved_slots there. A machine
-- with no entry keeps the pool's values. An entry may name a machine that is not
-- a member, or not yet: its limit then holds from its first run there.
-- What an entry may hold is checked by core.MachinePool.ValidateReservation.
ALTER TABLE machine_pools
    ADD COLUMN member_limits jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD CONSTRAINT machine_pools_member_limits_object CHECK (jsonb_typeof(member_limits) = 'object');
