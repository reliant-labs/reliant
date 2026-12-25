-- forge:backward-compatible — additive index; previous releases never read it

-- Migration: trigger_events_unskipped_index
--
-- The Inbox's failure episodes (store.InboxEpisodes, InboxEpisodeFailures):
-- each trigger's newest success and the failures after it. A skipped firing is
-- neither, and an event trigger's history is mostly skipped firings (76% of
-- the table, 2026-12-22), so the walk over
-- idx_trigger_events_trigger_occurred_id read mostly rows it discarded.
-- Partial, so it holds about a quarter of the table and a skipped firing
-- costs it no write. The predicate is store.episodeFiringSQL, word for word.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_trigger_events_unskipped
    ON trigger_events (trigger_id, occurred_at DESC, id DESC)
    WHERE outcome <> 'skipped' OR chat_id IS NOT NULL;
