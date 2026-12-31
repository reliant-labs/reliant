-- forge:backward-compatible — adds an index; no release depends on it being absent.

-- Migration: org_updates_resource_index
-- Created: 2026-12-31T08:48:41Z
--
-- The org feed rows of one chat or project that still hold a title or data:
-- what deleting it empties (org_feed_empty_deleted). Partial, so an emptied
-- row leaves the index.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_org_updates_resource_content
    ON public.org_updates (resource_id)
    WHERE title IS NOT NULL OR data <> '{}';
