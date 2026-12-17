-- forge:backward-compatible — validates existing rows against the widened CHECK 20261217094523 added NOT VALID; every row held the tighter 64 KiB bound, and nothing is written.

-- Migration: gtm_workflow_templates_definition_256k_validate
-- Created: 2026-12-17T02:34:17Z
--
-- 20261217094523_gtm_workflow_templates_definition_256k re-added
-- gtm_workflow_templates_definition_len NOT VALID (definition at most 256
-- KiB). Validate it here, in its own transaction: VALIDATE CONSTRAINT holds
-- SHARE UPDATE EXCLUSIVE, which does not block template reads or writes while
-- it scans. lock_timeout bounds the wait for it. A failed VALIDATE fails this
-- migration and leaves the NOT VALID CHECK enforcing new and updated rows.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_workflow_templates VALIDATE CONSTRAINT gtm_workflow_templates_definition_len;
