-- forge:backward-compatible — adds a foreign key the previous release already satisfies: it writes a task only under a plan it has read or inserts in the same statement. Deleting a plan there now removes its tasks too, which nothing could reach without the plan.

-- Migration: tasks_plan_fk
-- Created: 2026-12-31T08:48:41Z
--
-- A task goes with its plan, and a task written while its plan is being
-- deleted waits for that delete and is refused.
--
-- NOT VALID, and locked in the writers' order (plans, then tasks), as for
-- plans_thread_id_fkey in the migration before this one. Writes to plans wait
-- at most 5s for plans plus 2s for tasks, and a timeout applies nothing.
SET LOCAL lock_timeout = '5s';

LOCK TABLE plans IN SHARE ROW EXCLUSIVE MODE;

-- Holding the parent's lock: wait less for the child's. Longer than
-- deadlock_timeout, so an autovacuum in the way is cancelled first.
SET LOCAL lock_timeout = '2s';

ALTER TABLE tasks
    ADD CONSTRAINT tasks_plan_id_fkey FOREIGN KEY (plan_id)
    REFERENCES plans (id) ON DELETE CASCADE NOT VALID;
