-- forge:backward-compatible — adds a foreign key the previous release already satisfies: it writes a plan only onto a thread that exists, in one transaction with the thread when it creates both. Rows already there are not checked.

-- Migration: plans_thread_fk
-- Created: 2026-12-31T08:48:41Z
--
-- A plan goes with its thread, and a plan written while its thread is being
-- deleted waits for that delete and is refused.
--
-- NOT VALID: the key holds for every row written from here on and for every
-- delete of a thread, and adding it reads no row. Plans whose thread no longer
-- exists stay as they are and can still be updated: an update that leaves
-- thread_id as it was is not checked, unless the same transaction has updated
-- that row already, which nothing does to a plan.
--
-- Both tables are locked against writes (not reads) until this commits, for a
-- catalog change only. threads first, the order in which a transaction that
-- writes both takes them (BranchChat), so this cannot deadlock with one.
-- Writes to threads wait while this waits for its locks: at most 5s for
-- threads, then 2s for plans. A timeout applies nothing and the migrator tries
-- again.
SET LOCAL lock_timeout = '5s';

LOCK TABLE threads IN SHARE ROW EXCLUSIVE MODE;

-- Holding the parent's lock: wait less for the child's. Longer than
-- deadlock_timeout, so an autovacuum in the way is cancelled first.
SET LOCAL lock_timeout = '2s';

ALTER TABLE plans
    ADD CONSTRAINT plans_thread_id_fkey FOREIGN KEY (thread_id)
    REFERENCES threads (id) ON DELETE CASCADE NOT VALID;
