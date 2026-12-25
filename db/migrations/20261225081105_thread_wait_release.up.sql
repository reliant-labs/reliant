-- forge:backward-compatible — a nullable column with no default; the previous release neither reads nor writes it.

-- Migration: thread_wait_release
-- Created: 2026-12-25T08:11:05Z
--
-- wait_release_key names the thread's execute_tools dispatch whose waiting
-- tool calls (shell_wait, spawn_status, wait_for_machine) must end now, so a
-- continue-as-new handoff is not held by a wait (runtime/wait_release.go).
-- The workflow writes it and the running activity polls it; a key left by an
-- earlier dispatch matches no other, so it is never cleared. NULL: no wait of
-- this thread was ever released.
ALTER TABLE threads ADD COLUMN wait_release_key text;
