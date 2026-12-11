-- forge:backward-compatible — validates the existing rows against the purpose CHECKs 20261211101638_gtm_workflow_purpose_signal_watch widened NOT VALID; every existing row holds a value the narrower CHECK admitted, and nothing is written.

-- Migration: gtm_workflow_purpose_signal_watch_validate
-- Created: 2026-12-11T10:16:41Z
--
-- VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE, which blocks neither
-- reads nor writes while it scans. lock_timeout bounds the wait.
--
-- Post-deploy verification (prod): both constraints are validated:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm workflow purposes" \
--     "SELECT bool_and(convalidated) FROM pg_constraint WHERE conname IN ('gtm_campaign_workflows_purpose_known', 'gtm_workflow_templates_purpose_known')"
--
-- Rollback: none needed.
SET LOCAL lock_timeout = '5s';
ALTER TABLE gtm_campaign_workflows VALIDATE CONSTRAINT gtm_campaign_workflows_purpose_known;
ALTER TABLE gtm_workflow_templates VALIDATE CONSTRAINT gtm_workflow_templates_purpose_known;
