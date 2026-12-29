-- forge:backward-compatible — ANALYZE changes no schema and no row; the previous release never reads the column.

-- Migration: tool_calls_process_followed_statistics
--
-- A new column has no statistics, and the planner then takes nearly every row
-- to have a value. The reconciler's background-process sweep
-- (store.ListBackgroundedProcessToolCalls) would read all of tool_calls on
-- every pass, until autovacuum analyzes the table, which takes changes to a
-- tenth of it. Reads and writes go on while this runs. It is a file of its own
-- because ADD COLUMN's lock would last as long, and the index's file can hold
-- only its one statement.
ANALYZE tool_calls (process_followed_since);
