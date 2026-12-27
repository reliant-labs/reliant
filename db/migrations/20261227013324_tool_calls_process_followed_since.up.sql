-- forge:backward-compatible — one nullable column with no default (a catalog-only change) that the previous release never reads or writes; every existing row owes nothing, which is NULL.

-- Migration: tool_calls_process_followed_since
--
-- A call can be over while the command it moved to the background still runs:
-- something closed the call in the moment the machine answered the move. The
-- call keeps its end, and the write of that answer sets this column, so that
-- the reconciler, which asks each machine about its BACKGROUNDED calls, asks
-- about this process too. A process id alone does not say so: every
-- backgrounded call keeps its id after its process has ended.
ALTER TABLE tool_calls
    ADD COLUMN process_followed_since timestamptz;

COMMENT ON COLUMN tool_calls.process_followed_since IS
    'Set on a call that was over before its background process was: since when the reconciler follows the process. NULL once the process has ended, and for every other call.';
