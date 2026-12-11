-- forge:backward-compatible — widens the purpose CHECKs of gtm_campaign_workflows and gtm_workflow_templates (NOT VALID, validated in 20261211101641_gtm_workflow_purpose_signal_watch_validate); every value the previous release writes is still admitted, and it never writes the new ones.

-- Migration: gtm_workflow_purpose_signal_watch
-- Created: 2026-12-11T10:16:38Z
--
-- The GTM signal watcher's purpose (research/gtm/phase4/design-signal-inbox.md
-- §6.1): GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH, org-wide like the reply watcher
-- (its template declares no campaign_id). The CHECKs also admit the event
-- workflows' purposes (GTM_WORKFLOW_PURPOSE_EVENT_FINDER and
-- GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP, PR #4376), so whichever of the two
-- changes lands second keeps every value: a later migration that re-creates
-- these CHECKs must list all of them.
--
-- Each CHECK is dropped and added again, wider, NOT VALID in one ALTER (the
-- catalog change only, never a scan under ACCESS EXCLUSIVE); the next
-- migration validates the existing rows in its own transaction.
-- lock_timeout bounds the wait behind a long transaction, and the next
-- deploy retries.
--
-- Post-deploy verification (prod): no row uses the new value yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm workflow purposes" \
--     "SELECT (SELECT count(*) FROM gtm_workflow_templates WHERE purpose = 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH'), (SELECT count(*) FROM gtm_campaign_workflows WHERE purpose = 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH')"
--
-- Rollback: none needed. The previous release reads a row of a new purpose
-- as an unknown purpose (its enum's zero on the wire) and writes none.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_campaign_workflows
    DROP CONSTRAINT IF EXISTS gtm_campaign_workflows_purpose_known,
    ADD CONSTRAINT gtm_campaign_workflows_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER', 'GTM_WORKFLOW_PURPOSE_EVENT_FINDER', 'GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP', 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH')) NOT VALID;
ALTER TABLE gtm_workflow_templates
    DROP CONSTRAINT IF EXISTS gtm_workflow_templates_purpose_known,
    ADD CONSTRAINT gtm_workflow_templates_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER', 'GTM_WORKFLOW_PURPOSE_EVENT_FINDER', 'GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP', 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH')) NOT VALID;
