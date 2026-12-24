-- forge:backward-compatible — a nullable column with no default; the previous release neither reads nor writes it.

-- Migration: thread_extended_cache
-- Created: 2026-12-24T01:23:17Z
--
-- extended_cache_since is when the thread moved from Anthropic's 5-minute
-- prompt cache to the 1-hour one: its first Claude subscription request 5 to
-- 60 minutes after its previous one (handlers.threadCacheTTL). NULL is the
-- 5-minute cache. It is set once and never cleared, so the thread's
-- subscription requests keep one TTL across workers, model changes and
-- compaction; its requests to any other provider never use it. A forked
-- thread starts NULL.
ALTER TABLE threads ADD COLUMN extended_cache_since timestamptz;
