-- forge:backward-compatible — a new partial unique index over columns the previous release never writes (every row it inserts has a NULL dedupe_key, which the index leaves out).

-- Migration: questions_owner_dedupe_key_index
-- Created: 2026-11-29T19:52:01Z
--
-- One question per (owner, key): two runs asking with one key at once yield
-- one row, the loser's insert failing on this index and reading the winner's.
-- It also serves the lookup by key (mode get / withdraw).
--
-- CONCURRENTLY cannot run in a transaction block, so this is the only
-- statement in the file.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS questions_owner_dedupe_key ON public.questions (owner_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
