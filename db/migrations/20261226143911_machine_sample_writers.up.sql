-- forge:backward-compatible — one nullable column with no default; the previous release never names it, and its inserts name their columns.

-- Migration: machine_sample_writers
-- Created: 2026-12-26T12:34:22Z
--
-- What wrote most to the machine's disks in the sample's minute: an array of
-- at most ten objects of kind (core.DiskWriterKind), name, chat_id and bytes.
-- The daemon reports it only while work waits for the disk, so it is NULL in
-- nearly every row. It goes with its row after 7 days.
--
-- Rollback: none needed. The previous release never names this column.

ALTER TABLE machine_samples ADD COLUMN writers jsonb;
