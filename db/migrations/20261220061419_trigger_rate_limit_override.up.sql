-- forge:backward-compatible — two new nullable columns on triggers with a NOT VALID CHECK (validated in 20261220061431_trigger_rate_limit_override_validate); the previous release never names them, its inserts leave them NULL (the declaration's rate_limit, today's behaviour), and its reads select named columns.

-- Migration: trigger_rate_limit_override
-- Created: 2026-12-20T06:14:19Z
--
-- Per-activation rate_limit (platform event triggers, A2 R3). A trigger (an
-- activation of a declared trigger, or an ad hoc one) may carry its own
-- rate_limit: at most rate_limit_runs runs in any sliding window of
-- rate_limit_per_seconds. On an activation it replaces its declaration's
-- WorkflowTrigger.rate_limit whole, narrower or wider. NULL in both is no
-- override: the declaration's, as before. The bounds are triggerspec's
-- (MaxRateLimitRuns, MinRateLimitWindow, MaxRateLimitWindow).
--
-- The CHECK is added NOT VALID (every existing row is NULL and passes) and
-- validated in its own transaction by the next migration. lock_timeout bounds
-- the wait behind a long transaction.
--
-- Rollback: none needed. The previous release ignores the columns, so its
-- activations run under their declarations' rate_limit again.
SET LOCAL lock_timeout = '5s';
ALTER TABLE triggers
    ADD COLUMN rate_limit_runs integer,
    ADD COLUMN rate_limit_per_seconds integer,
    ADD CONSTRAINT triggers_rate_limit_override_bounds CHECK (
        (rate_limit_runs IS NULL AND rate_limit_per_seconds IS NULL)
        OR (rate_limit_runs BETWEEN 1 AND 1000 AND rate_limit_per_seconds BETWEEN 60 AND 604800)
    ) NOT VALID;
