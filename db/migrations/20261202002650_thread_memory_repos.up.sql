-- forge:backward-compatible — additive column with an empty default; older binaries never read or write it.

-- Migration: thread_memory_repos
-- Created: 2026-12-02T00:26:50Z
--
-- The nested repos whose memory (reliant.md) a thread's turns carry in full,
-- rather than as a one-line index entry: the repos the thread has worked in.
-- The set only grows within a thread, so the memory prefix of its requests
-- never flaps between full and indexed, compaction included (a compacted
-- history no longer shows the tool calls that touched a repo).
ALTER TABLE threads ADD COLUMN memory_repos text[] NOT NULL DEFAULT '{}';
