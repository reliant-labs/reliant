-- Migration: waits reconciliation
-- forge:backward-compatible — no schema changes.
-- Main already creates waits and wait_watches in 20261216171834_waits.up.sql.
-- Retain the allocated version without repeating that DDL.
SELECT 1;
