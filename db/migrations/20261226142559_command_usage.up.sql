-- forge:backward-compatible — nullable columns with no default; the previous release never names them, and its inserts and updates name their columns.

-- Migration: command_usage
-- Created: 2026-12-26T07:57:31Z, re-versioned 2026-12-26T14:25:59Z
--
-- What commands used of the machine they ran on (internal/commandusage), as
-- the machine's daemon measured each one when it ended.
--
-- step_executions: the finished commands of one node attempt together. CPU
-- time and bytes written are summed; the peak memory is the largest single
-- command's. NULL when the attempt ran none, or the daemon did not say.
--
-- tool_calls: one background command, written when its call is closed. Its
-- step's row was written long before it ended, so it is counted in its run's
-- total and under no step. NULL for every other call.
--
-- Rollback: none needed. The previous release never names these columns.

ALTER TABLE step_executions
    ADD COLUMN cpu_ms bigint,
    ADD COLUMN peak_memory_bytes bigint,
    ADD COLUMN written_bytes bigint;

ALTER TABLE tool_calls
    ADD COLUMN cpu_ms bigint,
    ADD COLUMN peak_memory_bytes bigint,
    ADD COLUMN written_bytes bigint;
