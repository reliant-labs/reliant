-- forge:backward-compatible — two new columns, one nullable and one with a constant default; the previous release never names them.

-- Migration: memory_episode_digest
--
-- An episode (L3, one past thread's digest; internal/memory/episode.go) says what the thread set out to do and what
-- it left open, beside the title, summary, outcome and refs it already holds. refs stays jsonb: since this release
-- its elements are {"kind": file | pr | deploy | issue | url | other, "ref": "..."}, and a bare string (written
-- before) reads as kind other. Episodes are still written only by the daily brief's consolidation step.
ALTER TABLE memory_episodes
    ADD COLUMN goal      text CHECK (goal IS NULL OR length(goal) BETWEEN 1 AND 500),
    ADD COLUMN open_ends text[] NOT NULL DEFAULT '{}' CHECK (cardinality(open_ends) <= 10);
