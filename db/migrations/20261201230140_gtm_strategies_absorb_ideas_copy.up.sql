-- forge:backward-compatible — data only: copies each gtm_ideas row not yet mapped into gtm_strategies (a proposed idea stored as the DRAFT the previous release edits) and maps it; changes no schema, rewrites no existing row, and leaves gtm_ideas unchanged.

-- Migration: gtm_strategies_absorb_ideas_copy
-- Created: 2026-12-01T23:01:40Z
--
-- The data half of 20261201230139_gtm_strategies_absorb_ideas, in its own
-- transaction: every idea not yet in gtm_idea_strategy_map is copied into a
-- strategy of its org by gtm_copy_idea_to_strategy, the mapping 20261201230139
-- documents. Ideas the write-through trigger already copied (written by the
-- previous release since 20261201230139) are mapped, and skipped. No stored
-- strategy status is rewritten (a DRAFT stays DRAFT, the stored form of a
-- proposal).
--
-- Locks. This file takes no table lock beyond ROW EXCLUSIVE on gtm_strategies
-- and gtm_idea_strategy_map (which blocks no read and no other write): it
-- inserts rows, and locks (FOR NO KEY UPDATE) each idea row it copies until it
-- commits, so the previous release's edit of an idea being copied waits for
-- the copy, then carries through the trigger onto the copied strategy. Reads
-- of every table, and writes of every other row, go on throughout.
--
-- Bound. The copy runs in one transaction, so how long it holds those row
-- locks grows with the ideas it copies. It refuses to start, before it locks
-- anything, when more than 50000 ideas are waiting to be copied (in practice:
-- one tenant, a few dozen). gtm_strategies' own size is not bounded: no
-- statement here scans it or locks it beyond ROW EXCLUSIVE (the id-collision
-- check is a primary key lookup per idea).
--
-- The manual path, past the bound. The refusal fails the deploy with nothing
-- written (this transaction rolls back), and golang-migrate leaves the schema
-- marked dirty at 20261201230140. Copy in batches, each its own transaction
-- (idempotent: an idea already mapped is skipped; the trigger keeps carrying
-- new writes meanwhile), until no more than 50000 wait:
--   SELECT gtm_copy_idea_to_strategy(i.id) FROM gtm_ideas i
--   WHERE NOT EXISTS (SELECT 1 FROM gtm_idea_strategy_map m WHERE m.idea_id = i.id)
--   ORDER BY i.id LIMIT 5000;
-- then clear the mark with `reliant db migrate force 20261201230139` and
-- redeploy: this migration copies the rest. Or, having measured that the
-- whole copy is quick enough, raise the bound for the migrator's sessions
-- instead of batching (and RESET it after the deploy):
--   ALTER DATABASE <db> SET reliant.gtm_absorb_ideas_max_copy = '<n>';
--
-- Post-deploy verification (prod): every idea was copied (the two counts are
-- equal):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm ideas folded into strategies" \
--     "SELECT (SELECT count(*) FROM gtm_ideas), (SELECT count(*) FROM gtm_idea_strategy_map)"
--
-- Rollback: none needed. The previous release reads the copied strategies
-- with statuses it knows (but REJECTED, see 20261201230139) and still has
-- every idea in gtm_ideas.
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    bound BIGINT := coalesce(nullif(current_setting('reliant.gtm_absorb_ideas_max_copy', true), '')::BIGINT, 50000);
    pending BIGINT;
    next_id TEXT;
BEGIN
    SELECT count(*) INTO pending FROM public.gtm_ideas i
    WHERE NOT EXISTS (SELECT 1 FROM public.gtm_idea_strategy_map m WHERE m.idea_id = i.id);
    IF pending > bound THEN
        RAISE EXCEPTION 'gtm_strategies_absorb_ideas_copy: % gtm_ideas rows wait to be copied, over this migration''s bound of %', pending, bound
            USING HINT = 'Copy them in batches first (SELECT gtm_copy_idea_to_strategy(i.id) FROM gtm_ideas i WHERE NOT EXISTS (SELECT 1 FROM gtm_idea_strategy_map m WHERE m.idea_id = i.id) ORDER BY i.id LIMIT 5000), then redeploy; see db/migrations/20261201230140_gtm_strategies_absorb_ideas_copy.up.sql.';
    END IF;
    FOR next_id IN
        SELECT i.id FROM public.gtm_ideas i
        WHERE NOT EXISTS (SELECT 1 FROM public.gtm_idea_strategy_map m WHERE m.idea_id = i.id)
        ORDER BY i.id
    LOOP
        PERFORM public.gtm_copy_idea_to_strategy(next_id);
    END LOOP;
END
$$;
