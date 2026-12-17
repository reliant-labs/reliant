-- forge:backward-compatible — widens a length CHECK; every existing row satisfies the new bound, and the previous release only writes ≤64 KiB

-- Migration: gtm_workflow_templates_definition_256k
-- Created: 2026-12-17T02:34:17Z
--
-- A GTM workflow template's definition may be up to 256 KiB (262144 bytes,
-- gtm.MaxWorkflowTemplateBytes), not 64 KiB: the seed templates with voice
-- passes (teardown-outreach, rebuild-outreach) were within 2 KiB of the old
-- bound. The CHECK is replaced under the same name, added NOT VALID so the
-- ACCESS EXCLUSIVE lock covers only the catalog change;
-- 20261217094524_gtm_workflow_templates_definition_256k_validate validates
-- it in its own transaction. Every row holds the old, tighter bound, so it
-- holds this one too.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_workflow_templates DROP CONSTRAINT gtm_workflow_templates_definition_len;
ALTER TABLE gtm_workflow_templates ADD CONSTRAINT gtm_workflow_templates_definition_len
    CHECK (btrim(definition) <> '' AND octet_length(definition) <= 262144) NOT VALID;
